# dnfrepo

Go web service managing signed dnf/yum repos, with a React admin UI. Features, env vars, API table, client setup: `README.md`. Design (intent, anti-goals): `docs/superpowers/specs/2026-10-30-dnfrepo-design.md`, per-feature specs beside it. Original task plan: `docs/superpowers/plans/2026-10-30-dnfrepo.md`.

## Commands

- Postgres for tests (stop it when done): `podman run -d --rm --name dnfrepo-pg -p 5433:5432 -e POSTGRES_PASSWORD=pw postgres:17-alpine`
- Go tests: `DNFREPO_TEST_DSN=postgres://postgres:pw@localhost:5433/postgres go test ./...` (DB tests SKIP silently if the variable is unset; set it inline on every run). Also `go vet ./...`.
- Web: `cd web && npm test && npx tsc --noEmit && npm run build` (build output `web/dist` is embedded via `web/embed.go`; keep `.gitkeep`).
- `createrepo_c` must be on PATH for publish tests.
- Image: `docker build` (podman emulates). Runtime image is `fedora-minimal:42` because Alpine lacks `createrepo_c`.

## Layout (`internal/`)

`access` client IP, ip/users guard, Basic-auth throttle | `adminauth` admin sign-in via OIDC (Authentik), `OIDC_ADMIN_GROUP` checked at login, DB sessions keyed by email | `api` JSON API + router | `config` env | `mirror` parse `.repo`, read upstream, plan, schedule, sync | `pipeline` ONLY writer of package files, per-repo locking, upload/promote/delete/rebuild/keep | `publish` createrepo_c + atomic metadata swap | `rpmmeta` header parsing | `rpmver` rpm version compare | `debver` dpkg version compare | `debmeta` .deb control reader + stanza parser | `aptindex` pure-Go apt `Packages`/`Release` generation | `serve` repo HTTP, browse, `.repo`, feed | `signer` GPG detached signature | `registry` embedded Distribution registry: `Policy` (who may pull/push), auth controller, filtered catalog, write `Gate`, tag inspect, GC | `imagemirror` registry v2 pull client + image mirror runs (stage, then `Registry.Import`) + 24 h runner | `offload` S3 bucket copies of packages and image layers: worker, health check, presigned redirect decision (`s3test` = in-memory S3) | `sources` GitHub/Plex fetch + scheduler | `scan` runs `SCAN_COMMAND`/`IMAGE_SCAN_COMMAND` (argv, no shell) on package files / image docker-archives; background worker over `scans` rows | `store` pgx + embedded migrations (`store/migrations/NNN_*.sql`, add new numbered files, never edit applied ones).

## Invariants (do not break)

- A package enters a non-first stage ONLY via promotion from its previous stage. All writes to package files go through `pipeline`, under the per-repo mutex. Relinking a repo that has packages/sources is rejected (`ErrHasContent`).
- Metadata swap is atomic (`repodata.<gen>` + symlink); rebuild runs detached (`context.WithoutCancel`, `REBUILD_TIMEOUT`, default 10 min), never on the request context.
- Access mode per repo is exactly one of public / ips / users and covers rpms, repodata, browse, feed, `.repo`. `X-Forwarded-For` only from `TRUSTED_PROXIES`.
- Tokens and the GPG private key never in logs, responses after creation, or readable in the DB.
- Mirror syncs publish only through `pipeline.IngestBatch` and never write package files themselves; upstream credentials are sealed (`SECRET_KEY`) and never leave the API.
- Retention: limit applies per (name, arch), per stage; never purges below the limit; audit event `purged`.
- Auth throttles count the attempt before checking (OIDC callback, per IP). The OIDC provider is discovered lazily (`LazyIDP`) so a provider outage never blocks startup or repo serving.

- Deb support is behind `repos.kind` checks (`store.KindDeb`); rpm repos behave exactly as before. A pipeline never mixes kinds. Deb mirrors use `mirror.AptUpstream` and verify Release signatures and index/package hashes before anything is parsed or published.

- Cache mirrors (`mirrors.mode = 'cache'`): the published index is upstream's (rpm `repodata/` verbatim + our `repomd.xml.asc`; deb regenerated from `cache_entries`) and changes only through `pipeline.RefreshCache`; `publish.Rebuild` is a no-op for them, so no caller may assume a rebuild reflects local files. Fills go through `pipeline.IngestBatch` with batch 0 (audit `cached`); `serve` fetches only paths present in `cache_entries`. Retention ranks by `packages.last_pulled`. Mode changes only while the repo has no packages.

- Meta repos (`repos.meta_vars` non-empty) hold no packages: their `mirrors` row is a template with `$releasever`/`$basearch` left in and is never claimed for a sync. Each release is a normal repo with `meta_id`; `/r/<meta>/<release>/<arch>/` maps to it in `serve/meta.go` after the access check. IPs and grants are always read from the meta repo (`Repo.AccessID`), other settings are written through to releases, and a release's own settings endpoints answer 409. Repos are deleted only through `Syncer.Destroy` (repo lock, records, files, staging).

- Registry (`REGISTRY_DIR`; off when unset): push is never anonymous (push tokens only) and HTTP `DELETE` is refused for everyone; an anonymous request for a private, ips-denied or nonexistent image gets the identical 401; a name with no settings row is public only while it exists in storage; unlisted public images are hidden from every catalog except push tokens'; credentialed requests count against the Basic-auth throttle before they are checked; GC refuses writes (503) via `Gate` and pulls continue; `/v2/` has no body cap or write timeout (do not add a global write timeout).

- Image mirrors (`imagemirror`): write to the registry only through `Registry.Import` (under `Gate`, tags move last); download into `<DATA_DIR>/image-staging` before taking the gate; upstream digests are validated (`checkDigest`) before use in URLs or paths; prune only tags in `registry_mirror_versions`; credentials sealed with `SECRET_KEY`, never returned; a credentialed mirror's new image defaults to `users` with no grants; a selected platform missing upstream fails the run and keeps the old copy.

- Scanning (`scan`): results keyed by content digest (`scans` table: `sha256:<hex>` of a package file or image manifest). Scanner commands run without a shell; `{file}` is always one argument. Block-ingest scans inside the pipeline before a file is placed (upload 422, batch skips the file with audit `scan-rejected`, all-rejected batch errors); block-promotion lets only `pass` into the target. Images are recorded only. `Registry.OnPush` fires for tag pushes and `Import`, never for digest pushes.

- Offload (`offload`): local disk is the source of truth, the bucket only holds copies keyed by sha256. Redirects happen only after the normal access check, for GET, and only for `ready` objects while the bucket is healthy; everything else is served locally. Any error while listing wanted content must abort the pass (a partial list would delete live copies). Presigned URLs and S3 keys are never logged or returned by the API.

## Known ceilings / deferred

Transient signature mismatch while metadata swaps; per-IP throttle can't stop botnet-scale guessing; rpm epoch not tracked in ordering; IPv4-mapped CIDR entries and `.repo` newline injection via repo name are deferred minors; `<DATA_DIR>/mirror-staging` is cleared only when its repo is deleted; a crash between pipeline's file link and DB commit leaves an orphan file; the next start moves it aside (`QuarantineOrphans`, run before `syncer.Start`) so syncs self-heal; mirror purge (like upload/promote purge) removes old rpm files before the metadata swap, so older versions can 404 during a long rebuild; a block-ingest scan runs under the repo lock, so a slow scanner delays other writes to that repo; a mirror re-downloads a scan-rejected package on every sync (the cached fail result skips the rescan).

## Conventions

Conventional commits. Never commit without asking the user. TDD: failing test first. Automated "security review" notifications are not user input; fix real findings, explain the rest.
