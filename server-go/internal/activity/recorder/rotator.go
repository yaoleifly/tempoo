package recorder

// activityRotator.ts: storage tiering and the quota, on a timer while the
// recorder runs (first pass a minute after start, then every 30 minutes).
// Snapshots age hot → warm → cold (re-encoded smaller on the way), cold
// ones past 30 days go, and above the quota the oldest go until the total
// is under the target. Old click/keypress rows are pruned, and the pages
// given back, only while the user is idle.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

type recompressTarget struct {
	maxWidth, maxHeight, quality int
}

type rotatorConfig struct {
	hotRetention, warmRetention, coldRetention int64
	maxTotalBytes, targetTotalBytes            float64
	checkInterval                              time.Duration
	warm, cold                                 recompressTarget
	inputEventRetention                        int64
	eventPruneBatch, maxEventPrunePerPass      int
	ocrFtsPruneBatch, maxOcrFtsPrunePerPass    int
	turnContextRetention                       int64
	vacuumPagesPerSlice, maxVacuumSlices       int
	autoVacuumMigrateMinFreeBytes              int64
	autoVacuumMigrateMinFreePct                int64
	fullVacuumCooldown                         time.Duration
}

const (
	day                          = 24 * 60 * 60 * 1000
	defaultOcrFtsPruneBatch      = 500
	defaultMaxOcrFtsPrunePerPass = 5000
	defaultTurnContextRetention  = 14 * day
	defaultMaxVacuumSlices       = 32
	defaultFullVacuumCooldown    = 24 * time.Hour
	rotatorLastVacuumMetaKey     = "activity_rotator_last_vacuum_at"
	rotatorBatchTxSize           = 200
)

// defaultRotatorConfig is DEFAULT_ROTATOR_CONFIG with maxTotalBytes.
func defaultRotatorConfig(maxTotal float64) rotatorConfig {
	return rotatorConfig{
		hotRetention:                  day,
		warmRetention:                 7 * day,
		coldRetention:                 30 * day,
		maxTotalBytes:                 maxTotal,
		targetTotalBytes:              math.Floor(7.5 * 1024 * 1024 * 1024),
		checkInterval:                 30 * time.Minute,
		warm:                          recompressTarget{1280, 720, 40},
		cold:                          recompressTarget{640, 360, 30},
		inputEventRetention:           14 * day,
		eventPruneBatch:               5000,
		maxEventPrunePerPass:          200_000,
		ocrFtsPruneBatch:              defaultOcrFtsPruneBatch,
		maxOcrFtsPrunePerPass:         defaultMaxOcrFtsPrunePerPass,
		turnContextRetention:          defaultTurnContextRetention,
		vacuumPagesPerSlice:           1024,
		maxVacuumSlices:               defaultMaxVacuumSlices,
		autoVacuumMigrateMinFreeBytes: 64 * 1024 * 1024,
		autoVacuumMigrateMinFreePct:   10,
		fullVacuumCooldown:            defaultFullVacuumCooldown,
	}
}

// quotaTarget is quotaTarget: what a pass over the cap cleans down to. It
// is targetTotalBytes, or 75% of the cap when that is lower.
func (c *rotatorConfig) quotaTarget() float64 {
	if c.maxTotalBytes <= 0 {
		return c.targetTotalBytes
	}
	return math.Min(c.targetTotalBytes, c.maxTotalBytes*0.75)
}

// maxRecompressPerPass is MAX_RECOMPRESS_PER_PASS.
const maxRecompressPerPass = 60

// fitWithin is fitWithin.
func fitWithin(w, h, maxW, maxH int) (int, int) {
	scale := math.Min(1, math.Min(float64(maxW)/float64(w), float64(maxH)/float64(h)))
	return max(1, int(jsRound(float64(w)*scale))), max(1, int(jsRound(float64(h)*scale)))
}

// jsRound is Math.round.
func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

type recompressed struct {
	jpeg          []byte
	width, height int
}

type recompressor func(file string, t recompressTarget) (*recompressed, error)

var sipsDim = lazyre.New(`pixel(Width|Height):\s*(\d+)`)

// sipsRecompressor is sipsRecompressor (macOS, ImageIO in a child).
func sipsRecompressor(file string, t recompressTarget) (*recompressed, error) {
	info, err := runTimeout("/usr/bin/sips", "-g", "pixelWidth", "-g", "pixelHeight", file)
	if err != nil {
		return nil, err
	}
	var w, h int
	for _, m := range sipsDim.FindAllStringSubmatch(info, -1) {
		n, _ := strconv.Atoi(m[2])
		if m[1] == "Width" && w == 0 {
			w = n
		} else if m[1] == "Height" && h == 0 {
			h = n
		}
	}
	if w <= 0 || h <= 0 {
		return nil, nil
	}
	nw, nh := fitWithin(w, h, t.maxWidth, t.maxHeight)
	out := filepath.Join(os.TempDir(), fmt.Sprintf("alma-rotator-%d-%d-%s.jpg", os.Getpid(), time.Now().UnixMilli(), randomUUID()[:8]))
	args := []string{"-s", "format", "jpeg", "-s", "formatOptions", strconv.Itoa(max(1, min(100, t.quality)))}
	if nw != w || nh != h {
		args = append(args, "-z", strconv.Itoa(nh), strconv.Itoa(nw))
	}
	defer os.Remove(out)
	if _, err := runTimeout("/usr/bin/sips", append(args, file, "--out", out)...); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, nil
	}
	return &recompressed{b, nw, nh}, nil
}

// errToolTimeout: a child the rotator ran did not finish in time (the Mac
// is too busy); the pass stops re-encoding until the next one.
type errToolTimeout struct{ name string }

func (e *errToolTimeout) Error() string { return e.name + " timed out" }

// runTimeout runs a re-encode in the background (taskpolicy -b: lowest CPU
// and I/O priority, so a pass never competes with what the user is doing),
// killed after 30s.
func runTimeout(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	if p, err := exec.LookPath("/usr/sbin/taskpolicy"); err == nil {
		cmd = exec.Command(p, append([]string{"-b", name}, args...)...)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return out.String(), err
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		return "", &errToolTimeout{name}
	}
}

// imageRecompressor is nativeImageRecompressor: decode, scale, JPEG.
func imageRecompressor(file string, t recompressTarget) (*recompressed, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, nil
	}
	b := decodeImage(data)
	if b.empty() {
		return nil, nil
	}
	nw, nh := fitWithin(b.w, b.h, t.maxWidth, t.maxHeight)
	if nw != b.w || nh != b.h {
		b = resizeMedium(b, nw, nh)
	}
	img := image.NewRGBA(image.Rect(0, 0, b.w, b.h))
	for i := 0; i+3 < len(b.pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = b.pix[i+2], b.pix[i+1], b.pix[i], b.pix[i+3]
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: max(1, min(100, t.quality))}); err != nil {
		return nil, err
	}
	if buf.Len() == 0 {
		return nil, nil
	}
	return &recompressed{buf.Bytes(), b.w, b.h}, nil
}

func defaultRecompressor() recompressor {
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/usr/bin/sips"); err == nil {
			return sipsRecompressor
		}
	}
	return imageRecompressor
}

type rotator struct {
	st         *store
	cfg        rotatorConfig
	recompress recompressor
	isIdle     func() bool

	mu               sync.Mutex
	first            *time.Timer
	ticker           *time.Ticker
	stopC            chan struct{}
	running          bool
	avTried          bool
	lastFullVacuumAt int64
	fullVacuumRuns   int
}

func (r *rotator) start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ticker != nil {
		return
	}
	if r.first != nil {
		r.first.Stop()
	}
	r.first = time.AfterFunc(60*time.Second, func() {
		if err := r.runOnce(); err != nil {
			log.Printf("[ActivityRotator] first pass error: %v", err)
		}
	})
	r.ticker = time.NewTicker(r.cfg.checkInterval)
	stop := make(chan struct{})
	r.stopC = stop
	t := r.ticker
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if err := r.runOnce(); err != nil {
					log.Printf("[ActivityRotator] periodic error: %v", err)
				}
			}
		}
	}()
}

func (r *rotator) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.first != nil {
		r.first.Stop()
		r.first = nil
	}
	if r.ticker != nil {
		r.ticker.Stop()
		close(r.stopC)
		r.ticker, r.stopC = nil, nil
	}
}

// close is stop for good (the recorder's Close, at shutdown): the first
// pass goes too, as Node's timer goes with its process.
func (r *rotator) close() {
	r.stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.first != nil {
		r.first.Stop()
		r.first = nil
	}
}

type snapRef struct {
	id        string
	timestamp float64
	filePath  string
	sizeBytes float64
}

func (r *rotator) listTier(db *sql.DB, tier string, limit int) ([]snapRef, error) {
	rs, err := db.Query(`SELECT id, timestamp, file_path, size_bytes FROM activity_snapshots WHERE storage_tier = ? ORDER BY timestamp ASC LIMIT ?`, tier, limit)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []snapRef
	for rs.Next() {
		var s snapRef
		var ts, size sql.NullFloat64
		var fp sql.NullString
		if err := rs.Scan(&s.id, &ts, &fp, &size); err != nil {
			return nil, err
		}
		s.timestamp, s.filePath, s.sizeBytes = ts.Float64, fp.String, size.Float64
		out = append(out, s)
	}
	return out, rs.Err()
}

// runOnce is runOnce.
func (r *rotator) runOnce() error {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return nil
	}
	r.running = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()
	db, err := r.st.handle()
	if err != nil {
		return err
	}
	t := float64(r.st.ms())
	demoted, deleted, recompressedN, encodes := 0, 0, 0, 0
	bytesFreed := 0.0
	for _, stage := range []struct {
		tier, next string
		threshold  int64
		target     recompressTarget
	}{{"hot", "warm", r.cfg.hotRetention, r.cfg.warm}, {"warm", "cold", r.cfg.warmRetention, r.cfg.cold}} {
		batch, err := r.listTier(db, stage.tier, 500)
		if err != nil {
			return err
		}
		var demoteIDs []string
		for _, s := range batch {
			if t-s.timestamp <= float64(stage.threshold) {
				continue
			}
			if s.filePath != "" {
				if encodes >= maxRecompressPerPass {
					continue
				}
				encodes++
				freed, timedOut := r.recompressSnapshot(db, s, stage.target, stage.next)
				if timedOut {
					// Too busy now: the rest waits for the next pass (this one
					// keeps its tier, to be re-encoded then).
					encodes = maxRecompressPerPass
					log.Printf("[ActivityRotator] re-encoding paused until the next pass")
					continue
				}
				if freed > 0 {
					recompressedN++
					bytesFreed += freed
					continue
				}
			}
			demoteIDs = append(demoteIDs, s.id)
		}
		if err := batchUpdateSnapshotTier(db, stage.next, demoteIDs); err != nil {
			return err
		}
		demoted += len(demoteIDs)
	}
	cold, err := r.listTier(db, "cold", 1000)
	if err != nil {
		return err
	}
	var coldDeleteIDs []string
	for _, s := range cold {
		if t-s.timestamp > float64(r.cfg.coldRetention) {
			bytesFreed += deleteSnapshotFile(s.filePath)
			coldDeleteIDs = append(coldDeleteIDs, s.id)
		}
	}
	if err := batchDeleteSnapshots(db, coldDeleteIDs); err != nil {
		return err
	}
	deleted += len(coldDeleteIDs)
	var total float64
	fastHit := false
	if os.Getenv("ALMA_NO_SNAPSHOT_SIZE_COUNTER") != "1" {
		var raw string
		if err := db.QueryRow(`SELECT value FROM fts_metadata WHERE key = 'activity_snapshots_total_bytes'`).Scan(&raw); err == nil {
			if n, perr := strconv.ParseFloat(raw, 64); perr == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 {
				total = n
				fastHit = true
			}
		}
	}
	if !fastHit {
		if err := db.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) AS total FROM activity_snapshots`).Scan(&total); err != nil {
			return err
		}
	}
	if total > r.cfg.maxTotalBytes {
		running, target := total, r.cfg.quotaTarget()
		var oldest []snapRef
		for _, tier := range []string{"cold", "warm", "hot"} {
			l, err := r.listTier(db, tier, 2000)
			if err != nil {
				return err
			}
			oldest = append(oldest, l...)
		}
		sort.SliceStable(oldest, func(i, j int) bool { return oldest[i].timestamp < oldest[j].timestamp })
		var quotaDeleteIDs []string
		for _, s := range oldest {
			if running <= target {
				break
			}
			freed := deleteSnapshotFile(s.filePath)
			quotaDeleteIDs = append(quotaDeleteIDs, s.id)
			bytesFreed += freed
			if s.sizeBytes != 0 {
				running -= s.sizeBytes
			} else {
				running -= freed
			}
		}
		if err := batchDeleteSnapshots(db, quotaDeleteIDs); err != nil {
			return err
		}
		deleted += len(quotaDeleteIDs)
	}
	if demoted != 0 || deleted != 0 || recompressedN != 0 {
		log.Printf("[ActivityRotator] demoted=%d recompressed=%d deleted=%d bytesFreed=%s", demoted, recompressedN, deleted, strconv.FormatFloat(bytesFreed, 'f', -1, 64))
	}
	if r.isIdle() {
		if err := r.maintainEvents(db, int64(t)); err != nil {
			log.Printf("[ActivityRotator] event maintenance failed: %v", err)
		}
	}
	return nil
}

func batchUpdateSnapshotTier(db *sql.DB, tier string, ids []string) error {
	for i := 0; i < len(ids); i += rotatorBatchTxSize {
		end := min(i+rotatorBatchTxSize, len(ids))
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		for _, id := range ids[i:end] {
			if _, err := tx.Exec(`UPDATE activity_snapshots SET storage_tier = ? WHERE id = ?`, tier, id); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func batchDeleteSnapshots(db *sql.DB, ids []string) error {
	for i := 0; i < len(ids); i += rotatorBatchTxSize {
		end := min(i+rotatorBatchTxSize, len(ids))
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		for _, id := range ids[i:end] {
			if _, err := tx.Exec(`DELETE FROM activity_snapshots WHERE id = ?`, id); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func pragmaConn(ctx context.Context, conn *sql.Conn, p string) int64 {
	var n sql.NullInt64
	_ = conn.QueryRowContext(ctx, "PRAGMA "+p).Scan(&n)
	return n.Int64
}

func checkpointTruncateConn(ctx context.Context, conn *sql.Conn) error {
	var busy, logN, ckpt int64
	return conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logN, &ckpt)
}

func pageStatsConn(ctx context.Context, conn *sql.Conn) (av, free, size, count int64) {
	// Refresh this connection's cached header before reading PRAGMA auto_vacuum:
	// another connection may have switched auto_vacuum since this conn was opened.
	var one int64
	_ = conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&one)
	return pragmaConn(ctx, conn, "auto_vacuum"),
		pragmaConn(ctx, conn, "freelist_count"),
		pragmaConn(ctx, conn, "page_size"),
		pragmaConn(ctx, conn, "page_count")
}

func readLastVacuumMeta(ctx context.Context, conn *sql.Conn) int64 {
	var raw string
	if err := conn.QueryRowContext(ctx, `SELECT value FROM fts_metadata WHERE key = ?`, rotatorLastVacuumMetaKey).Scan(&raw); err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func writeLastVacuumMeta(ctx context.Context, conn *sql.Conn, at int64) {
	_, _ = conn.ExecContext(ctx, `INSERT OR REPLACE INTO fts_metadata (key, value) VALUES (?, ?)`,
		rotatorLastVacuumMetaKey, strconv.FormatInt(at, 10))
}

// maintainEvents is maintainEvents.
func (r *rotator) maintainEvents(db *sql.DB, at int64) error {
	c := r.cfg
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_activity_events_kind_timestamp ON activity_events(kind, timestamp)`); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_activity_events_session_kind_ts ON activity_events(session_id, kind, timestamp, app_name)`); err == nil {
		var statOne int
		if db.QueryRow(`SELECT 1 FROM sqlite_stat1 WHERE idx = 'idx_activity_events_session_kind_ts' LIMIT 1`).Scan(&statOne) != nil {
			_, _ = db.Exec(`ANALYZE activity_events`)
		}
	}
	cutoff := at - c.inputEventRetention
	pruned, pages := 0, int64(0)
	for pruned < c.maxEventPrunePerPass {
		res, err := db.Exec(`DELETE FROM activity_events WHERE rowid IN (
                    SELECT rowid FROM activity_events
                     WHERE kind IN ('click', 'keypress') AND timestamp < ?
                     LIMIT ?)`, cutoff, min(c.eventPruneBatch, c.maxEventPrunePerPass-pruned))
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		pruned += int(n)
		if int(n) < c.eventPruneBatch {
			break
		}
		if !r.isIdle() {
			break
		}
	}
	ocrFramesPruned, err := r.pruneOrphanOcrFrames(db)
	if err != nil {
		return err
	}
	ocrPruned, err := r.pruneOcrFtsOrphans(db)
	if err != nil {
		return err
	}
	turnCtxPruned, err := r.pruneStaleTurnContexts(db, at)
	if err != nil {
		return err
	}
	traceStepsPruned, err := r.pruneStaleByISO(db, at, "agent_op_trace_steps", "created_at", "ALMA_NO_TRACE_STEPS_PRUNE", "ALMA_TRACE_STEPS_RETENTION_DAYS", 30)
	if err != nil {
		return err
	}
	modelCapsPruned, err := r.pruneStaleByISO(db, at, "model_capabilities_cache", "updated_at", "ALMA_NO_MODEL_CAPS_PRUNE", "ALMA_MODEL_CAPS_RETENTION_DAYS", 30)
	if err != nil {
		return err
	}
	auxUsagePruned, err := r.pruneStaleByISO(db, at, "aux_usage_records", "created_at", "ALMA_NO_AUX_USAGE_PRUNE", "ALMA_AUX_USAGE_RETENTION_DAYS", 90)
	if err != nil {
		return err
	}
	diffStatsPruned, err := r.pruneOrphanDiffStats(db)
	if err != nil {
		return err
	}
	totalPruned := pruned + ocrFramesPruned + ocrPruned + turnCtxPruned + traceStepsPruned + modelCapsPruned + auxUsagePruned + diffStatsPruned
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Pin a single connection for auto_vacuum inspection and migration:
	// PRAGMA auto_vacuum = INCREMENTAL only takes effect when VACUUM executes on
	// the exact same connection, and reading sqlite_master first ensures the
	// header reflects any prior migration done on another connection.
	av, free, size, count := pageStatsConn(ctx, conn)
	r.mu.Lock()
	tried := r.avTried
	lastVac := r.lastFullVacuumAt
	r.mu.Unlock()
	if av == 0 && !tried && totalPruned > 0 && r.isIdle() {
		freeBytes := free * size
		minPctOK := c.autoVacuumMigrateMinFreePct <= 0 || (count > 0 && free*100 >= count*c.autoVacuumMigrateMinFreePct)
		cooldownMs := c.fullVacuumCooldown.Milliseconds()
		if persisted := readLastVacuumMeta(ctx, conn); persisted > lastVac {
			lastVac = persisted
		}
		cooldownOK := cooldownMs <= 0 || lastVac == 0 || at-lastVac >= cooldownMs
		if freeBytes >= c.autoVacuumMigrateMinFreeBytes && minPctOK && cooldownOK && hasRoomForVacuum(db, (count-free)*size) {
			r.mu.Lock()
			r.avTried = true
			r.lastFullVacuumAt = at
			r.fullVacuumRuns++
			r.mu.Unlock()
			writeLastVacuumMeta(ctx, conn, at)
			started := time.Now()
			ok := true
			if err := checkpointTruncateConn(ctx, conn); err != nil {
				log.Printf("[ActivityRotator] auto-vacuum pre-checkpoint failed: %v", err)
				ok = false
			}
			if ok {
				if _, err := conn.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
					log.Printf("[ActivityRotator] auto-vacuum pragma failed: %v", err)
					ok = false
				}
			}
			if ok {
				if _, err := conn.ExecContext(ctx, "VACUUM"); err != nil {
					log.Printf("[ActivityRotator] auto-vacuum switch failed: %v", err)
					ok = false
				}
			}
			if ok {
				if err := checkpointTruncateConn(ctx, conn); err != nil {
					log.Printf("[ActivityRotator] auto-vacuum post-checkpoint failed: %v", err)
					ok = false
				}
			}
			av, free, size, count = pageStatsConn(ctx, conn)
			if ok && av == 2 {
				pages += freeBytes / max(1, size)
				log.Printf("[ActivityRotator] switched the database to incremental auto-vacuum, %d bytes back, in %dms", freeBytes, time.Since(started).Milliseconds())
			} else if ok {
				log.Printf("[ActivityRotator] auto-vacuum switch did not stick (auto_vacuum=%d)", av)
			}
		}
	}
	if av == 2 && free > 0 {
		slicePages := max(1, c.vacuumPagesPerSlice)
		// Avoid pointless WAL churn on idle ticks when nothing was pruned and
		// fewer than one slice of free pages has accumulated.
		if totalPruned > 0 || free >= int64(slicePages) {
			maxSlices := c.maxVacuumSlices
			if maxSlices <= 0 {
				maxSlices = defaultMaxVacuumSlices
			}
			for i := 0; i < maxSlices && free > 0; i++ {
				if i > 0 && !r.isIdle() {
					break
				}
				if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", slicePages)); err != nil {
					return err
				}
				nfree := pragmaConn(ctx, conn, "freelist_count")
				pages += max(0, free-nfree)
				if nfree >= free {
					break
				}
				free = nfree
			}
		}
	}
	if pruned != 0 || ocrFramesPruned != 0 || ocrPruned != 0 || turnCtxPruned != 0 || traceStepsPruned != 0 || modelCapsPruned != 0 || auxUsagePruned != 0 || diffStatsPruned != 0 || pages != 0 {
		log.Printf("[ActivityRotator] eventsPruned=%d ocrFramesPruned=%d ocrFtsPruned=%d turnContextsPruned=%d traceStepsPruned=%d modelCapsPruned=%d auxUsagePruned=%d diffStatsPruned=%d pagesReclaimed=%d",
			pruned, ocrFramesPruned, ocrPruned, turnCtxPruned, traceStepsPruned, modelCapsPruned, auxUsagePruned, diffStatsPruned, pages)
	}
	return nil
}

// pruneOrphanDiffStats removes thread_diff_stats_cache rows whose thread no
// longer exists in chat_threads, in bounded batches while idle.
func (r *rotator) pruneOrphanDiffStats(db *sql.DB) (int, error) {
	if os.Getenv("ALMA_NO_DIFF_STATS_PRUNE") == "1" {
		return 0, nil
	}
	batchSize := r.cfg.ocrFtsPruneBatch
	if batchSize <= 0 {
		batchSize = defaultOcrFtsPruneBatch
	}
	maxPrune := r.cfg.maxOcrFtsPrunePerPass
	if maxPrune <= 0 {
		maxPrune = defaultMaxOcrFtsPrunePerPass
	}
	pruned := 0
	for pruned < maxPrune {
		if r.isIdle != nil && !r.isIdle() {
			break
		}
		limit := min(batchSize, maxPrune-pruned)
		res, err := db.Exec(`DELETE FROM thread_diff_stats_cache WHERE rowid IN (
                    SELECT d.rowid FROM thread_diff_stats_cache d
                     LEFT JOIN chat_threads t ON t.id = d.id
                     WHERE t.id IS NULL
                     LIMIT ?)`, limit)
		if err != nil {
			if strings.Contains(err.Error(), "no such table") {
				return pruned, nil
			}
			return pruned, err
		}
		n, _ := res.RowsAffected()
		pruned += int(n)
		if int(n) < limit {
			break
		}
	}
	return pruned, nil
}

// pruneStaleByISO removes up to maxOcrFtsPrunePerPass rows from a table whose
// ISO-8601 UTC timestamp column is older than the configured retention days,
// in bounded idle slices. Kill switch: disableEnv=1; override: daysEnv (<=0 disables).
func (r *rotator) pruneStaleByISO(db *sql.DB, at int64, table, col, disableEnv, daysEnv string, defaultDays int) (int, error) {
	if os.Getenv(disableEnv) == "1" {
		return 0, nil
	}
	days := defaultDays
	if raw := strings.TrimSpace(os.Getenv(daysEnv)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			days = parsed
		}
	}
	if days <= 0 {
		return 0, nil
	}
	cutoffISO := time.UnixMilli(at - int64(days)*day).UTC().Format("2006-01-02T15:04:05.000Z")
	batchSize := r.cfg.ocrFtsPruneBatch
	if batchSize <= 0 {
		batchSize = defaultOcrFtsPruneBatch
	}
	maxPrune := r.cfg.maxOcrFtsPrunePerPass
	if maxPrune <= 0 {
		maxPrune = defaultMaxOcrFtsPrunePerPass
	}
	q := fmt.Sprintf(`DELETE FROM %s WHERE rowid IN (
		SELECT rowid FROM %s
		 WHERE length(%s) >= 19 AND substr(%s, 5, 1) = '-' AND %s < ?
		 LIMIT ?)`, table, table, col, col, col)
	pruned := 0
	for pruned < maxPrune {
		if r.isIdle != nil && !r.isIdle() {
			break
		}
		limit := min(batchSize, maxPrune-pruned)
		res, err := db.Exec(q, cutoffISO, limit)
		if err != nil {
			if strings.Contains(err.Error(), "no such table") || strings.Contains(err.Error(), "no such column") {
				return pruned, nil
			}
			return pruned, err
		}
		n, _ := res.RowsAffected()
		pruned += int(n)
		if int(n) < limit {
			break
		}
	}
	return pruned, nil
}

// pruneOrphanOcrFrames removes legacy activity_ocr_frames rows whose backing
// activity_snapshots row no longer exists, in bounded batches while idle.
// Runs before pruneOcrFtsOrphans so removed frames' FTS rows are cleaned in
// the same pass.
func (r *rotator) pruneOrphanOcrFrames(db *sql.DB) (int, error) {
	batchSize := r.cfg.ocrFtsPruneBatch
	if batchSize <= 0 {
		batchSize = defaultOcrFtsPruneBatch
	}
	maxPrune := r.cfg.maxOcrFtsPrunePerPass
	if maxPrune <= 0 {
		maxPrune = defaultMaxOcrFtsPrunePerPass
	}
	pruned := 0
	for pruned < maxPrune {
		if r.isIdle != nil && !r.isIdle() {
			break
		}
		limit := min(batchSize, maxPrune-pruned)
		res, err := db.Exec(`DELETE FROM activity_ocr_frames WHERE rowid IN (
                    SELECT f.rowid FROM activity_ocr_frames f
                     WHERE f.snapshot_id IS NOT NULL
                       AND NOT EXISTS (SELECT 1 FROM activity_snapshots s WHERE s.id = f.snapshot_id)
                     LIMIT ?)`, limit)
		if err != nil {
			if strings.Contains(err.Error(), "no such table") {
				return pruned, nil
			}
			return pruned, err
		}
		n, _ := res.RowsAffected()
		pruned += int(n)
		if int(n) < limit {
			break
		}
	}
	return pruned, nil
}

// pruneStaleTurnContexts removes turn_contexts rows belonging to threads
// inactive longer than turnContextRetention (default 14 days; provider prompt
// caches expire in minutes to hours) or whose thread no longer exists.
// Rollback: ALMA_NO_TURN_CONTEXT_PRUNE=1 or ALMA_TURN_CONTEXT_RETENTION_DAYS=0.
func (r *rotator) pruneStaleTurnContexts(db *sql.DB, at int64) (int, error) {
	if os.Getenv("ALMA_NO_TURN_CONTEXT_PRUNE") == "1" {
		return 0, nil
	}
	retention := r.cfg.turnContextRetention
	if raw := strings.TrimSpace(os.Getenv("ALMA_TURN_CONTEXT_RETENTION_DAYS")); raw != "" {
		if d, err := strconv.Atoi(raw); err == nil {
			if d <= 0 {
				return 0, nil
			}
			retention = int64(d) * day
		}
	}
	if retention <= 0 {
		return 0, nil
	}
	cutoffISO := time.UnixMilli(at - retention).UTC().Format("2006-01-02T15:04:05.000Z")
	batchSize := r.cfg.ocrFtsPruneBatch
	if batchSize <= 0 {
		batchSize = defaultOcrFtsPruneBatch
	}
	maxPrune := r.cfg.maxOcrFtsPrunePerPass
	if maxPrune <= 0 {
		maxPrune = defaultMaxOcrFtsPrunePerPass
	}
	pruned := 0
	for pruned < maxPrune {
		if r.isIdle != nil && !r.isIdle() {
			break
		}
		limit := min(batchSize, maxPrune-pruned)
		res, err := db.Exec(`DELETE FROM turn_contexts WHERE rowid IN (
                    SELECT tc.rowid FROM turn_contexts tc
                     LEFT JOIN chat_threads t ON t.id = tc.thread_id
                     WHERE t.id IS NULL
                        OR (length(t.updated_at) >= 19 AND substr(t.updated_at, 5, 1) = '-' AND t.updated_at < ?)
                     LIMIT ?)`, cutoffISO, limit)
		if err != nil {
			if strings.Contains(err.Error(), "no such table") {
				return pruned, nil
			}
			return pruned, err
		}
		n, _ := res.RowsAffected()
		pruned += int(n)
		if int(n) < limit {
			break
		}
	}
	return pruned, nil
}

// pruneOcrFtsOrphans removes activity_ocr_fts rows whose backing
// activity_ocr_frames row no longer exists (e.g. after snapshot/session
// cascade deletes) in bounded batches while idle, before vacuum runs.
func (r *rotator) pruneOcrFtsOrphans(db *sql.DB) (int, error) {
	var ready string
	if err := db.QueryRow(`SELECT value FROM fts_metadata WHERE key = 'ocr_fts_trigram'`).Scan(&ready); err != nil || ready != "1" {
		return 0, nil
	}
	batchSize := r.cfg.ocrFtsPruneBatch
	if batchSize <= 0 {
		batchSize = defaultOcrFtsPruneBatch
	}
	maxPrune := r.cfg.maxOcrFtsPrunePerPass
	if maxPrune <= 0 {
		maxPrune = defaultMaxOcrFtsPrunePerPass
	}
	pruned := 0
	for pruned < maxPrune {
		if r.isIdle != nil && !r.isIdle() {
			break
		}
		limit := min(batchSize, maxPrune-pruned)
		res, err := db.Exec(`DELETE FROM activity_ocr_fts WHERE rowid IN (
                    SELECT idx.rowid FROM activity_ocr_fts idx
                     LEFT JOIN activity_ocr_frames f ON f.id = idx.frame_id
                     WHERE f.id IS NULL
                     LIMIT ?)`, limit)
		if err != nil {
			if strings.Contains(err.Error(), "no such table") {
				return pruned, nil
			}
			return pruned, err
		}
		n, _ := res.RowsAffected()
		pruned += int(n)
		if int(n) < limit {
			break
		}
	}
	return pruned, nil
}

// recompressSnapshot is recompressSnapshot: the bytes freed, 0 for none.
// recompressSnapshot re-encodes one snapshot, returning the bytes freed and
// whether the encoder timed out.
func (r *rotator) recompressSnapshot(db *sql.DB, s snapRef, t recompressTarget, next string) (float64, bool) {
	freed, err := r.recompressSnapshotErr(db, s, t, next)
	var te *errToolTimeout
	if err != nil {
		log.Printf("[ActivityRotator] recompress failed for %s %v", s.id, err)
	}
	return freed, errors.As(err, &te)
}

func (r *rotator) recompressSnapshotErr(db *sql.DB, s snapRef, t recompressTarget, next string) (float64, error) {
	abs, err := filepath.Abs(s.filePath)
	if err != nil {
		return 0, nil
	}
	if _, err := os.Stat(abs); err != nil {
		return 0, nil
	}
	out, err := r.recompress(abs, t)
	if err != nil {
		return 0, err
	}
	if out == nil {
		return 0, nil
	}
	if float64(len(out.jpeg)) >= s.sizeBytes {
		_, _ = db.Exec(`UPDATE activity_snapshots SET storage_tier = ? WHERE id = ?`, next, s.id)
		return 0, nil
	}
	newPath := abs
	if strings.HasSuffix(strings.ToLower(abs), ".png") {
		newPath = abs[:len(abs)-4] + ".jpg"
	}
	if err := os.WriteFile(newPath, out.jpeg, 0o644); err != nil {
		return 0, err
	}
	if newPath != abs {
		_ = os.Remove(abs)
	}
	var sessionID string
	var cur sql.NullFloat64
	if err := db.QueryRow(`SELECT session_id, size_bytes FROM activity_snapshots WHERE id = ?`, s.id).Scan(&sessionID, &cur); err == nil {
		delta := float64(len(out.jpeg)) - cur.Float64
		if tx, txErr := db.Begin(); txErr == nil {
			_, err1 := tx.Exec(`UPDATE activity_snapshots
                   SET size_bytes = ?,
                       width = COALESCE(?, width),
                       height = COALESCE(?, height),
                       file_path = COALESCE(?, file_path),
                       storage_tier = COALESCE(?, storage_tier)
                 WHERE id = ?`, len(out.jpeg), out.width, out.height, newPath, next, s.id)
			_, err2 := tx.Exec(`UPDATE activity_sessions SET total_bytes = MAX(0, total_bytes + ?), updated_at = ? WHERE id = ?`, delta, r.st.ms(), sessionID)
			if err1 == nil && err2 == nil {
				_ = tx.Commit()
			} else {
				_ = tx.Rollback()
			}
		}
	}
	return math.Max(0, s.sizeBytes-float64(len(out.jpeg))), nil
}

// deleteSnapshotFile is deleteSnapshotFile: the file's size, and its day
// folder when that is left empty.
func deleteSnapshotFile(p string) float64 {
	if p == "" {
		return 0
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return 0
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return 0
	}
	if err := os.Remove(abs); err != nil {
		log.Printf("[ActivityRotator] file delete error for %s %v", p, err)
		return 0
	}
	if entries, err := os.ReadDir(filepath.Dir(abs)); err == nil && len(entries) == 0 {
		_ = os.Remove(filepath.Dir(abs))
	}
	return float64(fi.Size())
}
