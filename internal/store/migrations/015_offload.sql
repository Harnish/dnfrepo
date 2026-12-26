-- Downloads served from an S3-compatible bucket: opt-in per repo and per image.
ALTER TABLE repos ADD COLUMN offload boolean NOT NULL DEFAULT false;
ALTER TABLE registry_repos ADD COLUMN offload boolean NOT NULL DEFAULT false;
-- What the bucket holds (or should), one row per content sha256.
CREATE TABLE offload_objects (
  sha256 text PRIMARY KEY,
  size bigint NOT NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','ready','error')),
  error text NOT NULL DEFAULT '',
  uploaded_at timestamptz,
  unwanted_since timestamptz -- set while nothing with offload on references the content
);
CREATE INDEX offload_pending_idx ON offload_objects(sha256) WHERE status = 'pending';
