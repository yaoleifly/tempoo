// Package cards owns local shareable artifact cards: snapshotting HTML pages
// with their companion local media assets, serving standalone and inline views,
// exporting self-contained offline HTML, and publishing/updating/revoking
// public web shares via share.alma.now (or a self-hosted share-server).
package cards

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/store"
)

const (
	// Group is the route group's kill-switch name.
	Group = "cards"
	// DefaultShareServerURL is Alma's hosted web card sharing service.
	DefaultShareServerURL = "https://share.alma.now"
	// MaxRetainedVersions bounds historical snapshot folders kept per card on disk.
	MaxRetainedVersions = 10
	// MaxVersionsKept is an alias for MaxRetainedVersions.
	MaxVersionsKept = MaxRetainedVersions
)

// AssetEntry describes one bundled companion asset of a card.
type AssetEntry struct {
	Name   string `json:"name"`
	MIME   string `json:"mime"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// CardRecord is one row in artifact_cards.
type CardRecord struct {
	ID          string       `json:"id"`
	ThreadID    string       `json:"threadId,omitempty"`
	HerdrPaneID string       `json:"herdrPaneId,omitempty"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Version     int          `json:"version"`
	ContentHash string       `json:"contentHash"`
	EntryFile   string       `json:"entryFile"`
	CoverAsset  string       `json:"coverAsset,omitempty"`
	Assets      []AssetEntry `json:"assets"`
	TotalBytes  int64        `json:"totalBytes"`
	SourcePath  string       `json:"sourcePath,omitempty"`
	CreatedAt   string       `json:"createdAt"`
	UpdatedAt   string       `json:"updatedAt"`
}

// ShareRecord is one row in shared_cards.
type ShareRecord struct {
	SourceKey     string `json:"sourceKey"`
	CardID        string `json:"cardId,omitempty"`
	Slug          string `json:"slug"`
	ShareURL      string `json:"shareUrl"`
	ServerURL     string `json:"serverUrl"`
	OwnerToken    string `json:"-"` // never exposed in list API responses
	Title         string `json:"title"`
	PublishedHash string `json:"publishedHash"`
	CurrentHash   string `json:"currentHash,omitempty"`
	Visibility    string `json:"visibility"`
	ViewCount     int    `json:"viewCount"`
	ExpiresAt     string `json:"expiresAt,omitempty"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
	RevokedAt     string `json:"revokedAt,omitempty"`
}

const cardsSchemaSQL = `
CREATE TABLE IF NOT EXISTS artifact_cards (
	id TEXT PRIMARY KEY,
	thread_id TEXT NOT NULL DEFAULT '',
	herdr_pane_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	version INTEGER NOT NULL DEFAULT 1,
	content_hash TEXT NOT NULL,
	entry_file TEXT NOT NULL DEFAULT 'index.html',
	cover_asset TEXT NOT NULL DEFAULT '',
	asset_manifest TEXT NOT NULL DEFAULT '[]',
	total_bytes INTEGER NOT NULL DEFAULT 0,
	source_path TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifact_cards_thread ON artifact_cards(thread_id);

CREATE TABLE IF NOT EXISTS shared_cards (
	source_key TEXT PRIMARY KEY,
	card_id TEXT NOT NULL DEFAULT '',
	slug TEXT NOT NULL UNIQUE,
	share_url TEXT NOT NULL,
	server_url TEXT NOT NULL,
	owner_token TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	published_hash TEXT NOT NULL,
	visibility TEXT NOT NULL DEFAULT 'unlisted',
	view_count INTEGER NOT NULL DEFAULT 0,
	expires_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	revoked_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_shared_cards_slug ON shared_cards(slug);
`

type cardStore struct {
	root string
	mu   sync.Mutex
	db   *sql.DB
}

func newCardStore(dataDir string) *cardStore {
	return &cardStore{root: filepath.Join(dataDir, "cards")}
}

func (cs *cardStore) open() (*sql.DB, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.db != nil {
		return cs.db, nil
	}
	if cs.root == "" || cs.root == "cards" {
		return nil, errors.New("cards: data directory not configured")
	}
	if err := os.MkdirAll(cs.root, 0o755); err != nil {
		return nil, err
	}
	db, err := store.Open(filepath.Join(cs.root, "cards.db"))
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(cardsSchemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureSharedCardsColumns(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	cs.db = db
	return db, nil
}

// ensureSharedCardsColumns idempotently adds columns introduced after the
// initial shared_cards schema (e.g. view_count).
func ensureSharedCardsColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(shared_cards)`)
	if err != nil {
		return err
	}
	has := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		has[strings.ToLower(name)] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !has["view_count"] {
		if _, err := db.Exec(`ALTER TABLE shared_cards ADD COLUMN view_count INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return nil
}

// Close shuts down the dedicated cards database if open.
func (cs *cardStore) Close() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.db == nil {
		return nil
	}
	err := cs.db.Close()
	cs.db = nil
	return err
}

func (cs *cardStore) versionDir(cardID string, version int) string {
	return filepath.Join(cs.root, cardID, fmt.Sprintf("v%d", version))
}

func newCardID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "card_" + hex.EncodeToString(b[:])
}

func validCardID(id string) bool {
	if len(id) < 5 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func nowISO(now time.Time) string {
	return now.UTC().Format("2006-01-02T15:04:05.000Z")
}

// SaveSnapshot persists a bundled HTML page and its companion assets as a new
// card or the next version of existingID, returning the stored CardRecord and
// normalized HTML fragment.
func (cs *cardStore) SaveSnapshot(ctx context.Context, now time.Time, threadID, herdrPaneID, existingID, title, desc, sourcePath string, b *Bundle) (*CardRecord, error) {
	db, err := cs.open()
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(existingID)
	ver := 1
	createdAt := nowISO(now)
	if id != "" {
		if !validCardID(id) {
			return nil, errors.New("invalid cardId")
		}
		if prev, err := cs.GetCard(ctx, id); err == nil && prev != nil {
			ver = prev.Version + 1
			createdAt = prev.CreatedAt
			if title == "" {
				title = prev.Title
			}
			if desc == "" {
				desc = prev.Description
			}
		}
	} else {
		id = newCardID()
	}

	vdir := cs.versionDir(id, ver)
	if err := os.MkdirAll(vdir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(vdir, "index.html"), []byte(b.HTML), 0o644); err != nil {
		return nil, err
	}
	if len(b.Assets) > 0 {
		adir := filepath.Join(vdir, "assets")
		if err := os.MkdirAll(adir, 0o755); err != nil {
			return nil, err
		}
		for _, a := range b.Assets {
			if err := os.WriteFile(filepath.Join(adir, a.Name), a.Data, 0o644); err != nil {
				return nil, err
			}
		}
	}

	entries := make([]AssetEntry, 0, len(b.Assets))
	for _, a := range b.Assets {
		entries = append(entries, AssetEntry{
			Name:   a.Name,
			MIME:   a.MIME,
			Size:   int64(len(a.Data)),
			SHA256: a.SHA256,
		})
	}
	manifestRaw, _ := json.Marshal(entries)
	updatedAt := nowISO(now)

	_, err = db.ExecContext(ctx, `
		INSERT INTO artifact_cards (
			id, thread_id, herdr_pane_id, title, description, version,
			content_hash, entry_file, cover_asset, asset_manifest,
			total_bytes, source_path, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'index.html', ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title = excluded.title,
			description = excluded.description,
			version = excluded.version,
			content_hash = excluded.content_hash,
			cover_asset = excluded.cover_asset,
			asset_manifest = excluded.asset_manifest,
			total_bytes = excluded.total_bytes,
			source_path = excluded.source_path,
			updated_at = excluded.updated_at
	`, id, threadID, herdrPaneID, title, desc, ver, b.ContentHash, b.CoverAsset, string(manifestRaw), b.TotalBytes, sourcePath, createdAt, updatedAt)
	if err != nil {
		return nil, err
	}

	cs.pruneOldVersions(id, ver)

	return &CardRecord{
		ID:          id,
		ThreadID:    threadID,
		HerdrPaneID: herdrPaneID,
		Title:       title,
		Description: desc,
		Version:     ver,
		ContentHash: b.ContentHash,
		EntryFile:   "index.html",
		CoverAsset:  b.CoverAsset,
		Assets:      entries,
		TotalBytes:  b.TotalBytes,
		SourcePath:  sourcePath,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}, nil
}

type versionDirEntry struct {
	version int
	name    string
}

func parseVersionDir(name string) (int, bool) {
	if len(name) < 2 || name[0] != 'v' {
		return 0, false
	}
	for i := 1; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(name[1:])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (cs *cardStore) pruneOldVersions(cardID string, latest int) {
	cardDir := filepath.Join(cs.root, cardID)
	entries, err := os.ReadDir(cardDir)
	if err != nil {
		return
	}
	var vers []versionDirEntry
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if n, ok := parseVersionDir(e.Name()); ok {
			vers = append(vers, versionDirEntry{version: n, name: e.Name()})
		}
	}
	if len(vers) <= MaxRetainedVersions {
		return
	}
	sort.Slice(vers, func(i, j int) bool {
		if vers[i].version != vers[j].version {
			return vers[i].version < vers[j].version
		}
		return vers[i].name < vers[j].name
	})
	toRemove := len(vers) - MaxRetainedVersions
	for i := 0; i < len(vers) && toRemove > 0; i++ {
		if vers[i].version == latest {
			continue
		}
		_ = os.RemoveAll(filepath.Join(cardDir, vers[i].name))
		toRemove--
	}
}

func (cs *cardStore) GetCard(ctx context.Context, cardID string) (*CardRecord, error) {
	if !validCardID(cardID) {
		return nil, nil
	}
	db, err := cs.open()
	if err != nil {
		return nil, err
	}
	var c CardRecord
	var manifest string
	err = db.QueryRowContext(ctx, `
		SELECT id, thread_id, herdr_pane_id, title, description, version,
		       content_hash, entry_file, cover_asset, asset_manifest,
		       total_bytes, source_path, created_at, updated_at
		FROM artifact_cards WHERE id = ?
	`, cardID).Scan(
		&c.ID, &c.ThreadID, &c.HerdrPaneID, &c.Title, &c.Description, &c.Version,
		&c.ContentHash, &c.EntryFile, &c.CoverAsset, &manifest,
		&c.TotalBytes, &c.SourcePath, &c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(manifest), &c.Assets)
	if c.Assets == nil {
		c.Assets = []AssetEntry{}
	}
	return &c, nil
}

func (cs *cardStore) ReadCardHTML(ctx context.Context, cardID string) (*CardRecord, string, error) {
	c, err := cs.GetCard(ctx, cardID)
	if err != nil || c == nil {
		return nil, "", err
	}
	raw, err := os.ReadFile(filepath.Join(cs.versionDir(c.ID, c.Version), c.EntryFile))
	if err != nil {
		return nil, "", err
	}
	return c, string(raw), nil
}

func (cs *cardStore) CardAssetPath(ctx context.Context, cardID, name string) (string, string, error) {
	if !validCardID(cardID) || !validAssetName(name) {
		return "", "", nil
	}
	c, err := cs.GetCard(ctx, cardID)
	if err != nil || c == nil {
		return "", "", err
	}
	for _, a := range c.Assets {
		if a.Name == name {
			return filepath.Join(cs.versionDir(c.ID, c.Version), "assets", name), a.MIME, nil
		}
	}
	return "", "", nil
}

func (cs *cardStore) ReadCardBundle(ctx context.Context, cardID string) (*CardRecord, *Bundle, error) {
	c, html, err := cs.ReadCardHTML(ctx, cardID)
	if err != nil || c == nil {
		return nil, nil, err
	}
	assets := make([]BundledAsset, 0, len(c.Assets))
	for _, a := range c.Assets {
		p := filepath.Join(cs.versionDir(c.ID, c.Version), "assets", a.Name)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		assets = append(assets, BundledAsset{
			Name:   a.Name,
			MIME:   a.MIME,
			SHA256: a.SHA256,
			Data:   data,
		})
	}
	return c, &Bundle{
		HTML:        html,
		Assets:      assets,
		CoverAsset:  c.CoverAsset,
		ContentHash: c.ContentHash,
		TotalBytes:  c.TotalBytes,
	}, nil
}

func (cs *cardStore) GetShare(ctx context.Context, sourceKey string) (*ShareRecord, error) {
	if strings.TrimSpace(sourceKey) == "" {
		return nil, nil
	}
	db, err := cs.open()
	if err != nil {
		return nil, err
	}
	var s ShareRecord
	err = db.QueryRowContext(ctx, `
		SELECT s.source_key, s.card_id, s.slug, s.share_url, s.server_url, s.owner_token,
		       s.title, s.published_hash, COALESCE(c.content_hash, ''), s.visibility, s.view_count,
		       s.expires_at, s.created_at, s.updated_at, s.revoked_at
		FROM shared_cards s
		LEFT JOIN artifact_cards c ON c.id = s.card_id AND s.card_id != ''
		WHERE s.source_key = ?
	`, sourceKey).Scan(
		&s.SourceKey, &s.CardID, &s.Slug, &s.ShareURL, &s.ServerURL, &s.OwnerToken,
		&s.Title, &s.PublishedHash, &s.CurrentHash, &s.Visibility, &s.ViewCount,
		&s.ExpiresAt, &s.CreatedAt, &s.UpdatedAt, &s.RevokedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (cs *cardStore) GetShareBySlug(ctx context.Context, slug string) (*ShareRecord, error) {
	if strings.TrimSpace(slug) == "" {
		return nil, nil
	}
	db, err := cs.open()
	if err != nil {
		return nil, err
	}
	var s ShareRecord
	err = db.QueryRowContext(ctx, `
		SELECT s.source_key, s.card_id, s.slug, s.share_url, s.server_url, s.owner_token,
		       s.title, s.published_hash, COALESCE(c.content_hash, ''), s.visibility, s.view_count,
		       s.expires_at, s.created_at, s.updated_at, s.revoked_at
		FROM shared_cards s
		LEFT JOIN artifact_cards c ON c.id = s.card_id AND s.card_id != ''
		WHERE s.slug = ?
	`, slug).Scan(
		&s.SourceKey, &s.CardID, &s.Slug, &s.ShareURL, &s.ServerURL, &s.OwnerToken,
		&s.Title, &s.PublishedHash, &s.CurrentHash, &s.Visibility, &s.ViewCount,
		&s.ExpiresAt, &s.CreatedAt, &s.UpdatedAt, &s.RevokedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (cs *cardStore) ListActiveShares(ctx context.Context) ([]ShareRecord, error) {
	db, err := cs.open()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT s.source_key, s.card_id, s.slug, s.share_url, s.server_url, s.owner_token,
		       s.title, s.published_hash, COALESCE(c.content_hash, ''), s.visibility, s.view_count,
		       s.expires_at, s.created_at, s.updated_at, s.revoked_at
		FROM shared_cards s
		LEFT JOIN artifact_cards c ON c.id = s.card_id AND s.card_id != ''
		WHERE s.revoked_at = ''
		ORDER BY s.updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareRecord{}
	for rows.Next() {
		var s ShareRecord
		if err := rows.Scan(
			&s.SourceKey, &s.CardID, &s.Slug, &s.ShareURL, &s.ServerURL, &s.OwnerToken,
			&s.Title, &s.PublishedHash, &s.CurrentHash, &s.Visibility, &s.ViewCount,
			&s.ExpiresAt, &s.CreatedAt, &s.UpdatedAt, &s.RevokedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (cs *cardStore) UpsertShare(ctx context.Context, s *ShareRecord) error {
	db, err := cs.open()
	if err != nil {
		return err
	}
	vis := s.Visibility
	if vis == "" {
		vis = "unlisted"
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO shared_cards (
			source_key, card_id, slug, share_url, server_url, owner_token,
			title, published_hash, visibility, view_count, expires_at, created_at, updated_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')
		ON CONFLICT(source_key) DO UPDATE SET
			card_id = excluded.card_id,
			slug = excluded.slug,
			share_url = excluded.share_url,
			server_url = excluded.server_url,
			owner_token = excluded.owner_token,
			title = excluded.title,
			published_hash = excluded.published_hash,
			visibility = excluded.visibility,
			view_count = excluded.view_count,
			expires_at = excluded.expires_at,
			updated_at = excluded.updated_at,
			revoked_at = ''
	`, s.SourceKey, s.CardID, s.Slug, s.ShareURL, s.ServerURL, s.OwnerToken,
		s.Title, s.PublishedHash, vis, s.ViewCount, s.ExpiresAt, s.CreatedAt, s.UpdatedAt)
	return err
}

func (cs *cardStore) UpdateShareStats(ctx context.Context, sourceKey, visibility string, viewCount int, expiresAt, updatedAt string) error {
	db, err := cs.open()
	if err != nil {
		return err
	}
	if visibility == "" {
		visibility = "unlisted"
	}
	_, err = db.ExecContext(ctx, `
		UPDATE shared_cards
		SET visibility = ?, view_count = ?, expires_at = ?, updated_at = ?
		WHERE source_key = ? AND revoked_at = ''
	`, visibility, viewCount, expiresAt, updatedAt, sourceKey)
	return err
}

func (cs *cardStore) MarkShareRevoked(ctx context.Context, sourceKey, revokedAt string) error {
	db, err := cs.open()
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE shared_cards SET revoked_at = ?, updated_at = ? WHERE source_key = ?`, revokedAt, revokedAt, sourceKey)
	return err
}
