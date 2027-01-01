-- Passcode protection fields on shares
ALTER TABLE shares ADD COLUMN visibility TEXT NOT NULL DEFAULT 'unlisted';
ALTER TABLE shares ADD COLUMN passcode_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE shares ADD COLUMN passcode_salt TEXT NOT NULL DEFAULT '';

-- Per-IP and per-account fixed-window rate limits
CREATE TABLE IF NOT EXISTS rate_limits (
  bucket_key TEXT PRIMARY KEY,
  count INTEGER NOT NULL DEFAULT 0,
  window_start INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_rate_limits_window ON rate_limits(window_start);

-- Viewer abuse reports submitted from /s/:slug or POST /api/v1/report
CREATE TABLE IF NOT EXISTS abuse_reports (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  slug TEXT NOT NULL,
  reason TEXT NOT NULL,
  details TEXT NOT NULL DEFAULT '',
  reporter_ip_hash TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_abuse_reports_slug ON abuse_reports(slug);
CREATE INDEX IF NOT EXISTS idx_abuse_reports_created ON abuse_reports(created_at);
