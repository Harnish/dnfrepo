-- Security scan results, one row per content digest ('sha256:<hex>' of a package file or an
-- image manifest), so a promoted copy shares its result and a rescan covers every repo.
CREATE TABLE scans (
  digest text PRIMARY KEY,
  kind text NOT NULL CHECK (kind IN ('package','image')),
  image text NOT NULL DEFAULT '', -- image name, to find a manifest in the registry
  status text NOT NULL CHECK (status IN ('pending','pass','fail','error')),
  output text NOT NULL DEFAULT '',
  scanned_at timestamptz
);
CREATE INDEX scans_pending_idx ON scans(digest) WHERE status = 'pending';
-- Per repo: scan synchronously and refuse failing packages on upload/sync, and/or let
-- packages be promoted into the repo only once their scan passed.
ALTER TABLE repos ADD COLUMN scan_block_ingest boolean NOT NULL DEFAULT false;
ALTER TABLE repos ADD COLUMN scan_block_promotion boolean NOT NULL DEFAULT false;
