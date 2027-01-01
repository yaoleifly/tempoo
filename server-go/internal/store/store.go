// Package store opens the SQLite database the Node server owns
// (<data dir>/chat_threads.db) for the routes the Go server answers. Node
// creates and migrates the schema; the Go server opens the file only once
// Node is up, in WAL mode with Node's busy timeout, and writes in
// BEGIN IMMEDIATE transactions so a read-modify-write never upgrades a
// read lock under a concurrent Node writer.
package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/realpath"
)

// DBFile is the database's name inside the data directory.
const DBFile = "chat_threads.db"

// DataDir is where the Node server keeps its data (electron/headless/
// electron-shim.ts userData): ALMA_DATA_DIR, else the platform default.
func DataDir() string {
	if d := os.Getenv("ALMA_DATA_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "alma")
	case "windows":
		if a := os.Getenv("APPDATA"); a != "" {
			return filepath.Join(a, "alma")
		}
		return filepath.Join(home, "AppData", "Roaming", "alma")
	}
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, "alma")
	}
	return filepath.Join(home, ".local", "share", "alma")
}

// DesktopDataDir is where the Alma desktop app keeps its user data:
// ALMA_DATA_DIR if set; on Linux, $XDG_CONFIG_HOME/alma (or ~/.config/alma),
// matching desktop-native/internal/sidecar.DataDir and Electron userData;
// elsewhere the same as DataDir().
func DesktopDataDir() string {
	return desktopDataDirFor(runtime.GOOS, os.Getenv, os.UserHomeDir)
}

func desktopDataDirFor(goos string, getenv func(string) string, userHome func() (string, error)) string {
	if d := getenv("ALMA_DATA_DIR"); d != "" {
		return d
	}
	home, _ := userHome()
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "alma")
	case "windows":
		if a := getenv("APPDATA"); a != "" {
			return filepath.Join(a, "alma")
		}
		return filepath.Join(home, "AppData", "Roaming", "alma")
	}
	if x := getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "alma")
	}
	return filepath.Join(home, ".config", "alma")
}

// The SQLite VFS walks paths with filepath.EvalSymlinks, which on Windows
// can treat a junction (e.g. Scoop's current and data) as a non-directory.
// Resolve the parent by handle: the database itself may not exist yet.
func databasePath(path string) string {
	if runtime.GOOS == "windows" && filepath.IsAbs(path) {
		// Not onto a network share: SQLite takes no file://server/share/ URI,
		// and a mapped drive (Z:\) opens as it is.
		if dir, err := realpath.Native(filepath.Dir(path)); err == nil && !strings.HasPrefix(dir, `\\`) {
			return filepath.Join(dir, filepath.Base(path))
		}
	}
	return path
}

// Open opens the database at path, with sqlite-vec loaded on every
// connection (driver.go).
func Open(path string) (*sql.DB, error) {
	c, err := newConnector(DSN(databasePath(path)))
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(4)
	// A connection's Wasm memory grows to its largest query (page cache,
	// sorter, statements) and never shrinks; closing idle connections and
	// rotating long-lived ones under steady load gives that memory back.
	// Reopening costs about a millisecond.
	db.SetConnMaxIdleTime(ConnMaxIdle)
	db.SetConnMaxLifetime(ConnMaxLifetime)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// CreateIncremental starts a new database file the way Node's initialize()
// does: auto_vacuum = INCREMENTAL before anything else, then WAL (which
// writes page 1). Open's DSN sets WAL first, after which auto_vacuum can no
// longer change, so a new file goes through this first (internal/schema).
func CreateIncremental(path string) error {
	c, err := newConnector(uriPath(databasePath(path)))
	if err != nil {
		return err
	}
	db := sql.OpenDB(c)
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA auto_vacuum = INCREMENTAL", "PRAGMA journal_mode = WAL"} {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// OpenReadOnly opens another SQLite file read-only (better-sqlite3's
// {readonly: true}) through the same driver and scan rules as Open. The
// file is opened on first use, like sql.Open.
func OpenReadOnly(path string) (*sql.DB, error) {
	c, err := newConnector(uriPath(path) + "?mode=ro&_pragma=cache_size(-" + strconv.Itoa(CacheKiB) + ")&_timefmt=sqlite")
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(2)
	db.SetConnMaxIdleTime(ConnMaxIdle)
	db.SetConnMaxLifetime(ConnMaxLifetime)
	return db, nil
}

// TableExists reports whether the schema has a table (Node may be older or
// newer than the Go code reading it).
func TableExists(db *sql.DB, name string) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0, err
}

// DSN is path as a SQLite "file:" URI with the server's settings: Node's
// busy timeout, WAL, SQLite's 2 MB page cache (CacheKiB), BEGIN IMMEDIATE
// for every transaction, foreign keys on as on Node's connection, and time
// values left as the strings Node wrote (driver.go).
//
// Foreign keys are a setting of the connection, and the pool hands the same
// connections to everybody. Nobody turns them off, not even for a moment:
// from then on that connection's deletes leave rows behind
// (TestNobodyTurnsForeignKeysOff).
func DSN(path string) string {
	return uriPath(path) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=cache_size(-" + strconv.Itoa(CacheKiB) + ")&_txlock=immediate&_timefmt=sqlite"
}

// CacheKiB is each connection's page cache. Every connection is its own
// Wasm instance whose memory only grows, so a cache the size of Node's would
// stay resident four times over once the pool has read that many pages; the
// OS file cache holds the rest. ScanCacheKiB is for the one query that wants
// more (WithScanCache).
const (
	ConnMaxIdle     = 2 * time.Minute
	ConnMaxLifetime = 10 * time.Minute
	CacheKiB        = 8000
	ScanCacheKiB    = 16000
)

// WithScanCache runs fn with tx's connection holding a 16 MB page cache
// (better-sqlite3's SQLITE_DEFAULT_CACHE_SIZE): a vec0 scan rereads 6 MB
// vector chunks, and 2 MB makes the memory search 5x slower. The cache goes
// back to CacheKiB after, freeing the pages for the connection's next query.
func WithScanCache(tx *sql.Tx, fn func() error) error {
	if _, err := tx.Exec("PRAGMA cache_size = -" + strconv.Itoa(ScanCacheKiB)); err != nil {
		return err
	}
	err := fn()
	if _, rerr := tx.Exec("PRAGMA cache_size = -" + strconv.Itoa(CacheKiB)); err == nil {
		err = rerr
	}
	return err
}

// uriPath is path as a SQLite "file:" URI without a query. SQLite decodes
// %XX in a URI path and ends the path at ? or #. A Windows path keeps its
// drive letter: "file:C:/x/y.db".
func uriPath(path string) string {
	r := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23")
	return "file:" + r.Replace(filepath.ToSlash(path))
}
