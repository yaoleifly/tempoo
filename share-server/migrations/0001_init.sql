CREATE TABLE IF NOT EXISTS shares (
  slug TEXT PRIMARY KEY,
  owner_sub TEXT NOT NULL DEFAULT '',
  owner_token_hash TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  cover_asset TEXT NOT NULL DEFAULT '',
  content_hash TEXT NOT NULL DEFAULT '',
  asset_manifest TEXT NOT NULL DEFAULT '[]',
  total_bytes INTEGER NOT NULL DEFAULT 0,
  view_count INTEGER NOT NULL DEFAULT 0,
  expires_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  revoked_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_shares_owner ON shares(owner_sub);
CREATE INDEX IF NOT EXISTS idx_shares_expires ON shares(expires_at);
