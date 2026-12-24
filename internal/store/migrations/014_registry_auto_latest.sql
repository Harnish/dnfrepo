-- When on, pushing a commit-SHA tag also moves the image's "latest" tag to it.
ALTER TABLE registry_repos ADD COLUMN auto_latest boolean NOT NULL DEFAULT false;
