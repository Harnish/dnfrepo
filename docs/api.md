# dnfrepo API

JSON API used by the admin UI and available to scripts. Examples assume `BASE=https://dnfrepo.example.org` and `TOKEN=dnfr_...`.

## Authentication

Create an **API token** in the UI (API tokens page, shown once) and send it on every request:

```
Authorization: Bearer dnfr_...
```

- A token has full admin API access. Give each script its own and revoke it from the UI when done.
- Bearer requests do not need the `X-Requested-With` header. Browser sessions (cookie) still do on state-changing requests.
- An invalid token is rejected with `401`; it never falls back to a session cookie.
- Tokens are stored only as a SHA-256 hash. The audit log records the actor as `token:<name>`.
- Token management itself (`/api/auth/tokens`) needs a signed-in browser session; a token cannot create or revoke tokens.

Errors are JSON: `{"error":"message"}`.

## Repo kinds

`POST /api/repos` takes `kind` (`rpm` default, or `deb`). For `deb` it also takes `suite` (default slug; `^[a-z0-9][a-z0-9.-]*$`), `components` (default `["main"]`) and `arches` (default `["amd64","arm64"]`, at least one besides `all`); these fields on an rpm repo are `400`. Repo objects return `kind`, and for deb `suite`, `components`, `arches`. `PATCH /api/repos/{slug}` accepts `arches` for deb repos (`409` for rpm); it only affects future uploads, promotions and indexing. A repo can only be linked behind a repo of the same kind (`409`).

## Packages

A package file is an rpm, or for a deb repo a `.deb` named `<Package>_<version without epoch>_<Arch>.deb` (`400` if the name does not match the control data). Deb package objects add `component`, and `version` holds the full Debian version including any epoch, with `release` empty. Promoting into a deb repo that does not accept the package's component or architecture is `409`. A Plex source on a deb repo is `409`.

Rpm filenames must match `^[A-Za-z0-9][A-Za-z0-9._+~-]*\.rpm$`; URL-encode them in paths.

### Upload: `POST /api/repos/{slug}/packages`

`multipart/form-data` with the rpm in the `file` part. The repo must be the **first stage** of its pipeline. Maximum size is `MAX_UPLOAD_BYTES` (default 1 GiB).

```
curl -fsS -H "Authorization: Bearer $TOKEN" -F file=@foo-1.0-1.x86_64.rpm "$BASE/api/repos/dev/packages"
```

`201`:
```json
{"filename":"foo-1.0-1.x86_64.rpm","name":"foo","version":"1.0","release":"1","arch":"x86_64","sha256":"…","size":12345,"added_at":"2026-11-10T20:00:00Z","last_pulled":"2026-11-10T20:00:00Z","origin_batch_id":null}
```

| Status | Meaning |
|---|---|
| 400 | no multipart body or no `file` part, not a valid rpm, or bad filename |
| 404 | repo not found |
| 409 | repo is not a first stage, or a file with that name already exists |
| 413 | file larger than `MAX_UPLOAD_BYTES` |
| 422 | the repo blocks ingest on scan and the file did not pass (body names the result) |

Metadata is rebuilt and signed before the response returns. Retention is applied afterwards.

### List: `GET /api/repos/{slug}/packages`

`200`: array of the objects above, each with `scan`: `pending`, `pass`, `fail`, `error`, or `""` when never scanned (always `""` while scanning is off), and `source`: `github:owner/name` or `plex` when a source of this repo brought it in, else `""`.

### Delete: `DELETE /api/repos/{slug}/packages/{filename}`

```
curl -fsS -X DELETE -H "Authorization: Bearer $TOKEN" "$BASE/api/repos/dev/packages/foo-1.0-1.x86_64.rpm"
```

`200`: `{"status":"deleted"}`. `400` bad filename, `404` repo or package not found. Works on any stage. Metadata is rebuilt.

### Promote: `POST /api/repos/{slug}/promote`

Copy files from `{slug}` into its next stage. All-or-nothing.

```
curl -fsS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"filenames":["foo-1.0-1.x86_64.rpm","bar-2.3-1.noarch.rpm"]}' "$BASE/api/repos/dev/promote"
```

`200`:
```json
{"to":"test","promoted":["foo-1.0-1.x86_64.rpm"],"skipped":["bar-2.3-1.noarch.rpm"]}
```
`skipped` lists files already present in the next stage with identical content.

| Status | Meaning |
|---|---|
| 400 | `filenames` empty, or a bad filename |
| 404 | repo or a named file not found |
| 409 | repo has no next stage, the next stage already has a *different* file with that name, or the next stage blocks promotion on scan and a package has not passed (the body names them; unscanned ones are queued). Nothing is promoted |

**By batch**: send `{"batch":12}` instead of `filenames` to promote every package in `{slug}` that came from sync batch 12 (promoted packages keep their batch, so the same id works in later stages). Give exactly one of the two (`400` otherwise); `404` if the batch has no packages in this repo.

A mirror repo refuses uploads and sources (`409`), and cannot be linked behind another repo (`409`).

## Mirrors

A mirror is an empty first-stage repo that syncs from an upstream dnf repo, or for a deb repo from an apt archive. Credentials are write-only: the token is stored encrypted (needs `SECRET_KEY`) and never returned. Keep tokens out of shell history, e.g. build the body with `jq` from an env var.

### Parse a .repo file: `POST /api/mirror/parse-repo`

```
jq -n --rawfile f fedora.repo '{repo_file:$f}' |
  curl -fsS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d @- "$BASE/api/mirror/parse-repo"
```

`200 {"sections":[{"id":"fedora","name":"Fedora $releasever","url_kind":"metalink","variables":["basearch","releasever"],"has_credentials":false}]}`. `400` if no section has a baseurl/metalink/mirrorlist. `repo_file` may also be just the http(s) URL of the file, here and in the `PUT` below; the server fetches it.

For apt, add `"kind":"deb"` and give a deb822 `.sources` file, its URL, or `ppa:user/ppa-name`: `200 {"sources":[{"upstream_url":"https://ppa.launchpadcontent.net/git-core/ppa/ubuntu/","suite":"noble","components":["main"],"arches":[],"gpg_key":"-----BEGIN PGP…","key_file":""}]}`, one entry per suite. Use one as the body of the `PUT` below (set `arches` when empty, and `require_signature`). `key_file` is a `Signed-By` path the server cannot read.

### Configure: `PUT /api/repos/{slug}/mirror`

Body: `upstream_url` **or** `repo_file` (+ `section` when it has several, `vars` for its `$variables`), and optionally `username`, `token`, `clear_credentials`, `gpg_key` (armored), `require_signature`, `arches`, `include`, `exclude` (globs on package name), `keep_latest` (0 = all), `mode` (`sync` default, or `cache`; omitted keeps the stored mode; changing it on a repo with packages is `409`), `schedule` `{frequency: manual|daily|weekly|monthly, time_of_day:"HH:MM", timezone, weekdays:[0-6, 0=Sunday], day_of_month, paused}`. In cache mode `POST .../mirror/sync` refreshes the index only (status `refreshed`); see README "Cache mode". `last_pulled` on packages is when the file was last downloaded (or stored).

```
jq -n --arg tok "$UPSTREAM_TOKEN" '{upstream_url:"https://pkgs.example.org/el9/x86_64/", username:"ci", token:$tok,
  arches:["x86_64","noarch"], schedule:{frequency:"daily", time_of_day:"03:00", timezone:"UTC"}}' |
  curl -fsS -X PUT -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d @- "$BASE/api/repos/el9/mirror"
```

- `$releasever`, `$basearch` and `$arch` in the URL make the repo a **meta repo** (see [Releases](#releases-of-a-meta-repo)): their `vars` may list several values (`"44 45"`). Later `PUT`s take the URL with its variables, need no `vars`, and apply to every release.
- Other variables are substituted and a metalink/mirrorlist is resolved to its first URL now; the resolved URL is stored. From a `.repo` file an http(s) `gpgkey` is fetched and `repo_gpgcheck=1` sets `require_signature`; `username`/`password` become the credentials.
- PUT replaces every field except the credentials: an omitted `gpg_key`, filter or `schedule` is cleared. Omitting `token` keeps the stored one (this needs `SECRET_KEY`); `token:""` clears it; `clear_credentials:true` removes username and token. Only the first http(s) `gpgkey` URL of a `.repo` section is used.
- `200`: the config (as GET). `400`: bad URL or schedule, `{"error","missing_vars":[...]}`, `{"error","sections":[ids]}` when a section must be chosen, credentials without `SECRET_KEY`, `require_signature` without a key. `409`: repo has packages or sources, or is a later stage.

**Deb mirrors:** `PUT` on a deb repo takes `upstream_url` (the archive base, e.g. `https://deb.debian.org/debian/`), `suite` (required), `components` and `arches` (required, at least one real arch; they are also stored on the repo), plus the credential, `gpg_key`, `require_signature`, `include`, `exclude`, `keep_latest` and `schedule` fields above. `repo_file` is `400` for deb repos (read it with `parse-repo` first), and `suite`/`components` on an rpm repo are `400`. `GET` additionally returns `suite` and `components`.

### Releases of a meta repo

The import's `200` also has `created` and `failed` lists; if no wanted release exists upstream it is `400` and nothing is saved. In `GET /api/repos`, a meta repo has `meta_vars`, and a release has `meta` (its meta repo's slug), `release` and `arch`.

`POST /api/repos/{slug}/releases` with `{"releases":["46"],"arches":["x86_64"]}` adds every combination not there yet and starts syncing it. An omitted list means every value already in use.

- `201 {"created":[{"slug":"pv-46","release":"46","arch":""}],"failed":[{"release":"46","arch":"aarch64","error":"..."}]}`
- `400` bad value, or none could be created (`failed` says why). `409` not a meta repo, or already added.

`DELETE /api/repos/{slug}/releases?release=44&arch=x86_64` (one or both) destroys every matching release with its packages, metadata and history: `200 {"destroyed":["pv-44-x86-64"]}`. `404` no match. `409` if any of them is syncing or linked to a stage; then none is removed.

On a release itself, changing access, retention, scanning, offload or the mirror, and deleting the repo, are `409`: use its meta repo.

### Read / remove: `GET`, `DELETE /api/repos/{slug}/mirror`

`GET` returns the config plus `state` (`idle`/`running`), `last_run`, `last_status`, `last_error`, `next_run`, `has_credentials`; `username` is shown, the token never. `DELETE` turns the repo back into a normal first stage, keeping its packages (`409` while a sync runs; deleting the repo itself is also `409` while a sync runs). Both `404` if the repo is not a mirror.

### Sync now: `POST /api/repos/{slug}/mirror/sync`

```
curl -fsS -X POST -H "Authorization: Bearer $TOKEN" "$BASE/api/repos/el9/mirror/sync"
```

`202 {"status":"started"}`; poll `GET .../mirror` for the result. `409` if a sync is running, `404` if not a mirror. Sync writes are audited as `mirror:<slug>`; the request itself as `sync-requested` by the caller.

### Batches: `GET /api/repos/{slug}/batches`

`200 [{"id":12,"started_at":"…","finished_at":"…","status":"synced","added":40,"error":""}]`, newest first (at most 100). Lists the repo's own sync batches and, in later stages, the batches its packages were promoted from; for those, `added` is how many of the batch's packages are in this repo. `origin_batch_id` on a package names its batch.

## Dedup

### Sweep: `POST /api/dedup`

Replaces identical rpm files (same sha256 and size) across all repos with hardlinks to one copy. Both files are re-hashed from disk first; the swap is an atomic rename, so readers never see a missing file. `200 {"linked":3,"bytes_saved":18219,"skipped":0}`. `skipped` counts duplicates left alone (file missing, content mismatch, or on another filesystem). No metadata rebuild is needed. Each affected repo gets a `deduped` audit event. Works whether or not `DEDUP` is set.

## Security scanning

Off unless `SCAN_COMMAND` (packages) or `IMAGE_SCAN_COMMAND` (images) is set; see the README. Results are keyed by content digest, `sha256:<hex>` of the package file or the image manifest.

| | |
|---|---|
| `GET /api/scan` | `{"packages":true,"images":false}`: which kinds are scanned |
| `GET /api/scans/{digest}` | `{"digest":"sha256:…","kind":"package","image":"","status":"fail","output":"…","scanned_at":"…"}`; `image` is the repo name for images; `output` is the last 64 KiB. `404` when never scanned |
| `POST /api/repos/{slug}/scan` | queue every package in the repo, or one with `{"filename":"…"}`. `409` when package scanning is off |
| `POST /api/registry/scan?name=&tag=` | queue an image tag. `404` unknown tag, `409` when image scanning is off |
| `PATCH /api/repos/{slug}` `{"scan_block_ingest":true,"scan_block_promotion":false}` | per-repo blocking. Ingest applies to first stages (scan before placement); promotion applies to later stages (only `pass` enters) |

Image tags in `GET /api/registry/repo` carry the same `scan` field as packages. Blocked mirror syncs and cache fills skip the package and log `scan-rejected` in the repo's activity.

## Tokens (browser session only)

| | |
|---|---|
| `GET /api/auth/tokens` | list `[{id,name,created_by,created_at}]` (never the secret) |
| `POST /api/auth/tokens` `{"name":"ci"}` | `201 {"id":1,"name":"ci","token":"dnfr_..."}`; the token is shown only here |
| `DELETE /api/auth/tokens/{id}` | revoke |

## Registry image mirrors

Admin session or API token. Credentials are write-only: responses carry `has_credentials`.

| | |
|---|---|
| `GET /api/registry/mirrors` | list: `id, upstream, tag, local_name, platforms, keep, username, has_credentials, upstream_digest, last_run, last_status, last_error` |
| `POST /api/registry/mirrors` `{"upstream":"docker.io/plexinc/pms-docker:latest","local_name":"plexinc/pms-docker","platforms":["linux/amd64"],"keep":3,"username":"u","token":"t"}` | add; all but `upstream` optional (local name = upstream path, keep 3, platforms none = all). 201, then the first run starts. 400 bad reference / digest-pinned / keep < 1 / bad platform / credentials without `SECRET_KEY`; 409 a mirror for that local name and tag exists |
| `PUT /api/registry/mirrors/{id}` `{"platforms":[],"keep":5}` | edit platforms, keep and credentials (`username` omitted keeps them, `""` clears them, `username`+`token` replaces them). Upstream, tag and local name are fixed. A platform change forces a copy and starts a run |
| `DELETE /api/registry/mirrors/{id}` | stop mirroring; the local image and tags stay |
| `POST /api/registry/mirrors/{id}/run` | check now (202; the result lands on the mirror row) |
| `POST /api/registry/mirrors/inspect` `{"upstream":"…","username":"…","token":"…"}` or `{"id":12}` | upstream digest and platforms (`[]` for a single-platform image); `{id}` uses the stored credentials. 502 with the upstream error |
| `POST /api/registry/mirrors/tags` `{"upstream":"…","username":"…","token":"…"}` | `{"tags":[…]}`: the upstream's tags, newest version first (rpm version order; named tags such as `latest` after versions). Any tag in `upstream` is ignored. 502 with the upstream error |

## Other endpoints

`GET /api/usage` returns bytes per repo, how much of it is hardlinked (deduped), and the total with its real on-disk size. `GET /healthz` (liveness) and `GET /readyz` (503 when `DATA_DIR` can't be written within 2 s) need no authentication. For the rest see the table in the README. All need the same authentication, except `GET /api/auth/methods`, `GET /api/auth/oidc/*` and `POST /api/auth/local`.

## CI example

```
set -euo pipefail
curl -fsS -H "Authorization: Bearer $DNFREPO_TOKEN" -F file=@"$RPM" "$BASE/api/repos/dev/packages"
# after tests pass:
curl -fsS -H "Authorization: Bearer $DNFREPO_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"filenames\":[\"$(basename "$RPM")\"]}" "$BASE/api/repos/dev/promote"
```
