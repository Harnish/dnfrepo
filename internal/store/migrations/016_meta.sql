-- Meta repos: one mirror definition whose URL has $releasever and/or $basearch, with a normal
-- repo per release/arch behind it. meta_vars lists the variables used, in URL path order;
-- non-empty marks a meta repo. Its mirrors row is the template and is never synced.
ALTER TABLE repos ADD COLUMN meta_vars text[] NOT NULL DEFAULT '{}';
ALTER TABLE repos ADD COLUMN meta_id bigint REFERENCES repos(id);
ALTER TABLE repos ADD COLUMN meta_release text NOT NULL DEFAULT '';
ALTER TABLE repos ADD COLUMN meta_arch text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX repos_meta_release ON repos(meta_id, meta_release, meta_arch) WHERE meta_id IS NOT NULL;
-- template only: what upstream_url is (baseurl, metalink, mirrorlist) and the unresolved gpgkey URL
ALTER TABLE mirrors ADD COLUMN url_kind text NOT NULL DEFAULT 'baseurl';
ALTER TABLE mirrors ADD COLUMN key_url text NOT NULL DEFAULT '';
