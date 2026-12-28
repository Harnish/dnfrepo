# dnfrepo

A self-hosted package server for a homelab or small team. One Go binary (plus PostgreSQL) serves:

- **signed dnf/yum (rpm) and apt (deb) repositories**, filled by upload, by GitHub release and Plex sources, or by mirroring an upstream repo, either fully synced or as a pull-through cache;
- **dev → test → prod pipelines**, where packages move between stages only by promotion;
- **a Docker/OCI container registry** with per-image pull access and token-only pushes;
- **a React admin UI** and a JSON API, with admins signing in through OpenID Connect (Authentik).

## Features

**Repos**

- Many repos, each served at `/r/<slug>/` with metadata signed by an instance GPG key: `createrepo_c` metadata for rpm (`repo_gpgcheck=1`), pure-Go `Packages`/`Release`/`InRelease` for deb.
- **Two formats:** a repo is `rpm` or `deb`, fixed at creation; a pipeline never mixes them. See "apt/deb repos" below.
- **Pipelines:** link repos in a chain. Only the first repo takes uploads, sources and mirrors; later repos get packages only by promoting from the previous one (one or many packages, or a whole sync batch, all-or-nothing).
- **Access, one mode per repo:** `public`, `ips` (IP/CIDR allowlist), or `users` (HTTP Basic auth with per-user tokens). It covers packages, metadata, the browse page, the feed and the `.repo` file.
- **Retention:** keep only the newest N versions of each package (default limit plus per-package overrides; 0 = unlimited), per name and arch, ordered with rpm or dpkg version rules. Enforced after every upload or promotion and when the limits are saved; each stage has its own limits.
- **Dedup:** identical packages (same sha256 and size) share one file through hardlinks. Promotion always links; `DEDUP=true` also links new uploads, syncs and sources, and `POST /api/dedup` merges duplicates already on disk. Needs one filesystem for all repos.
- **Security scanning:** run JFrog Xray (`jf scan`), Black Duck Detect, Trivy, Grype or any CLI scanner on every new package and image. Results and scanner output show per package and tag; each repo can refuse packages that fail on ingest, or accept promotions only once the scan passed. See "Security scanning" below.
- Browse page, `<slug>.repo` file and RSS feed per repo, and an activity log of every upload, promotion, purge and sync.

**Getting packages in**

- **Upload** an `.rpm` or `.deb` in the UI or with the API (`curl` with an API token).
- **Sources** (first stage only): the latest GitHub release asset (`owner/name`, rpm or deb) and Plex Media Server. Checked when added, then every 24 h (first check a minute after startup), or on demand (*Check now*).
- **Mirrors:** copy an upstream dnf repo (base URL or a pasted `.repo` file) or a Debian/Ubuntu suite on a schedule, with arch and name filters, upstream signature checks and sealed credentials. Each sync is a batch you can promote as a unit. See "Mirror repos" below.
- **Cache mirrors (pull-through):** publish upstream's index but download a package only the first time a host asks for it, then keep the ones hosts pulled most recently. Saves disk and bandwidth when hosts use a small part of a big repo. See "Cache mode" below.

**Container registry** (optional, `REGISTRY_DIR`)

- The Distribution registry, embedded under `/v2/`: no sidecar.
- Pull access per image (`public` / `ips` / `users`, sharing the repo users), pushes only with push tokens, an opt-in public browse page (`/browse/registry`), tag deletion and garbage collection from the UI. See "Container registry" below.
- **Image mirrors:** follow an upstream tag such as `docker.io/plexinc/pms-docker:latest`, copying only when it changes, with selectable CPU types and the last N versions kept as dated tags.

**Admin**

- Sign-in through OpenID Connect, limited to one group; or a single local admin for a homelab. Admin API tokens for scripts.
- The UI shows each repo in tabs (packages, sources or mirror, batches, access, retention, activity, pipeline), with sortable, filterable, paginated package and source lists. The packages list shows when each package was added.
- Works on a phone: on narrow screens every table turns into one card per row, each value labelled with its column, and sortable columns become buttons above the cards.
- The login page explains what dnfrepo does, for people who land on it. After sign-in, the footer shows the running version and build.

## Screenshots

| | |
|---|---|
| ![Login page with the feature summary beside the sign-in form](docs/screenshots/login.jpg) | ![Repo list with disk usage per repo and the new-repo form](docs/screenshots/repos.jpg) |
| Login page | Repos, with the version footer |
| ![Packages tab sorted by date added](docs/screenshots/packages.jpg) | ![Sources tab with GitHub release sources](docs/screenshots/sources.jpg) |
| Packages: sortable columns (here by date added), filter, paging | Sources: GitHub releases, checked every 24 h |
| ![Activity log for a repo](docs/screenshots/activity.jpg) | ![Container registry images with per-image access](docs/screenshots/registry.jpg) |
| Activity | Container registry: images, Listed, pull access |
| ![Packages tab on a phone, one card per package](docs/screenshots/mobile.jpg) | |
| On a phone: one card per row | |

## Run

```
docker build --build-arg VERSION=$(git describe --tags --always) --build-arg BUILD=$(git rev-parse --short HEAD) -t dnfrepo .
docker run -d --name dnfrepo -p 8080:8080 -v dnfrepo-data:/data \
  -e DATABASE_URL=postgres://user:pass@db/dnfrepo \
  -e BASE_URL=https://repo.example.org \
  -e OIDC_ISSUER=https://auth.example.org/application/o/dnfrepo/ \
  -e OIDC_CLIENT_ID=... -e OIDC_CLIENT_SECRET=... \
  dnfrepo
```

`VERSION` and `BUILD` are optional; without them the UI footer and the startup log show `dev (build unknown)`. The GitHub and GitLab pipelines pass the branch and commit; a `v*` tag on GitHub passes the tag and also pushes the image as `:1.2.3` and `:1.2`.

### Kubernetes (Helm)

`charts/dnfrepo` deploys the image from `ghcr.io/harnish/dnfrepo` (override `image.repository`/`image.tag`). Create the secrets first (`dnfrepo-secrets` with `DATABASE_URL`, `dnfrepo-oidc` with `OIDC_CLIENT_ID`/`OIDC_CLIENT_SECRET`; names and keys are values), then:

```
helm install dnfrepo charts/dnfrepo --set baseURL=https://repo.example.org \
  --set oidc.issuer=https://auth.example.org/application/o/dnfrepo/ --set ingress.enabled=true --set ingress.host=repo.example.org
```

One replica with a `Recreate` strategy, since `/data` cannot be shared. Data uses a PVC by default; set `persistence.existingClaim` or `persistence.hostPath` instead. Optional secrets (`adminEmail`/`adminPassword`, `secretKey`) are enabled by giving their `name`.

Admins sign in through OpenID Connect (built for Authentik). Only members of the `OIDC_ADMIN_GROUP` group can get in; the group is checked at login, so removing someone takes effect when their session expires (12 hours).

Authentik setup: create an OAuth2/OpenID Provider (confidential client) with redirect URI `<BASE_URL>/api/auth/oidc/callback` and scopes `openid email profile`, bind it to an Application, and create the admin group (default name `dnfrepo-admins`). The ID token must carry a `groups` claim; Authentik's default `profile` scope mapping provides it. The provider is contacted on first login, not at boot, so repo serving keeps working while Authentik is down (admin login returns 503 until it's back).

Admin sign-in limits to know about:

- **Removal is not instant.** Group membership is read only at login. Removing or disabling someone in Authentik does not end a session they already have; it lasts up to 12 hours. To cut access sooner, delete their rows: `DELETE FROM admin_sessions WHERE email = '<their email>';`.
- **Audit attribution uses the `email` claim.** Access is decided only by the `groups` claim, but the audit log records the email. An admin who can edit their own email in Authentik could appear in the log as another admin. Disable self-service email editing in Authentik (user settings stage) if attribution matters to you.

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | required | PostgreSQL DSN |
| `BASE_URL` | required | Public URL, used in `.repo` files and the OIDC redirect URI |
| `LISTEN_ADDR` | `:8080` | HTTP listen address |
| `DATA_DIR` | `/data` | rpms, metadata, and the GPG key (`gpg/signing-key.asc`, mode 0600) — back this up |
| `TRUSTED_PROXIES` | empty | Comma-separated IPs/CIDRs of reverse proxies whose `X-Forwarded-For` is trusted (needed for `ips` mode behind a proxy) |
| `ADMIN_EMAIL` `ADMIN_PASSWORD` | empty | Homelab bypass: set both and the login page shows an email/password form instead of Authentik; the `OIDC_*` vars then become optional. One shared admin, same 12 h session and per-IP throttle. Use a long random password and keep it in a Secret |
| `OIDC_ISSUER` | required (unless local admin set) | Issuer URL, e.g. `https://auth.example.org/application/o/<slug>/` |
| `OIDC_CLIENT_ID` `OIDC_CLIENT_SECRET` | required (unless local admin set) | From the Authentik provider |
| `OIDC_ADMIN_GROUP` | `dnfrepo-admins` | Group whose members are admins |
| `GITHUB_TOKEN` | empty | Avoids GitHub API rate limits for sources (60 requests an hour without it, 5,000 with). When GitHub refuses checks and no token is set, the admin UI shows a notice with the steps to get one |
| `MAX_UPLOAD_BYTES` | 1 GiB | Per-rpm upload limit |
| `MIRROR_MAX_RPM_BYTES` | 4 GiB | Per-rpm limit for mirror downloads |
| `SECRET_KEY` | empty | Seals mirror upstream credentials (username/token) in the database. Needed only when a mirror uses credentials. If you remove or change it later, stored credentials can no longer be decrypted: clear them and enter them again |
| `REBUILD_TIMEOUT` | `10m` | Cap for one metadata rebuild (Go duration, e.g. `30m`); raise it for very large mirrors |
| `REGISTRY_DIR` | empty | Enables the container registry (Docker/OCI) and stores its data here (the standard registry layout, so an existing `registry` data directory can be reused). The directory must be writable by the dnfrepo user |
| `REGISTRY_HOST` | host of `BASE_URL` | Hostname shown in pull commands; set it when the registry has its own hostname |
| `SCAN_COMMAND` | (off) | Scanner run on each package file, e.g. `jf scan {file}`. `{file}` becomes the file path; exit 0 = pass, any other exit = findings. Run directly, not through a shell. See "Security scanning" |
| `IMAGE_SCAN_COMMAND` | (off) | Scanner run on each pushed or mirrored image, given as a `docker save`-style tar at `{file}`, e.g. `trivy image --input {file} --exit-code 1`. Needs `REGISTRY_DIR` |
| `SCAN_TIMEOUT` | `10m` | Longest one scan may run before it counts as an error |
| `S3_ENDPOINT` `S3_BUCKET` `S3_ACCESS_KEY_ID` `S3_SECRET_ACCESS_KEY` | (off) | S3-compatible bucket for download offload; set all four. The endpoint is `https://host` only. Keep the key in a Secret. See "Download offload" |
| `S3_REGION` | `auto` | Bucket region (`auto` for Cloudflare R2) |
| `S3_PREFIX` | empty | Key prefix. Must not be shared with another dnfrepo: unknown objects under `<prefix>/sha256/` are deleted |
| `S3_LOCAL_CIDRS` | empty | Comma-separated IPs/CIDRs always served from this server. Needs real client addresses (`TRUSTED_PROXIES`) |
| `DEDUP` | `false` | When `true`, a newly uploaded, mirrored or source-fetched rpm is hardlinked to an identical existing file (same sha256 and size) instead of stored again. Needs repos on one filesystem; otherwise it keeps a normal copy. Promotion always hardlinks. Existing duplicates: `POST /api/dedup` |

TLS is not handled by the app: put it behind a reverse proxy (and set `TRUSTED_PROXIES`). Use HTTPS for `users`-mode repos, since Basic auth sends the token on every request.

## Container registry

Set `REGISTRY_DIR` and dnfrepo serves a Docker/OCI registry under `/v2/` (the Distribution registry, embedded: one process, no sidecar). Point a hostname at dnfrepo (e.g. `registry.example.org`) and set `REGISTRY_HOST` to it.

- **Pull access is per image** (Registry page): `public`, `ips` or `users` (users are the same *Repo users* as for rpm/deb repos, granted per image). An image with no settings is public, so existing anonymous pulls keep working.
- **Listed** (off by default) puts a public image on the read-only browse page `/browse/registry` and in the anonymous catalog. Unlisted images can still be pulled by name if access allows; they are just not advertised.
- **Auto latest** (per image, off by default): when a commit-SHA tag is pushed (7-40 hex digits such as `841d583`, or `sha-841d583`), `latest` moves to that image. Other tags (`dev`, `v1.2.3`) leave it alone. It applies from the next push; turning it on or off does not touch the current `latest`. An all-digit tag such as `20261224` also looks like a SHA.
- **Pushing is never anonymous.** Create a *Push token* (admin UI), then `docker login registry.example.org -u <token name>` with the token as the password. `docker login` does not verify the token (a repo user's token is only valid per image, so the server cannot judge it at login); a wrong token shows up as 401 on the first push. The exception is an admin API token (`dnfr_...`), which never works here and is refused at login. A push token may push and pull any image; a first push creates the image with the defaults (public, unlisted). Deleting over the registry HTTP API is refused; delete tags and run garbage collection from the admin UI.
- **Anonymous and unknown names look the same:** an anonymous request for an image that is private or does not exist gets the same 401, so names are not revealed. The catalog (`/v2/_catalog`) shows anonymous callers only Listed public images; a push token sees everything; a repo user also sees the images they are granted.
- **Garbage collection** (admin UI) removes untagged manifests and unreferenced layers. Pushes are refused with 503 while it runs and it waits up to 60 s for running uploads first (else it aborts and deletes nothing); pulls continue. A client that is between uploading its layers and pushing its manifest when GC starts can lose those layers (standard registry behaviour); it just retries the push.
- No body-size limit or write timeout applies to `/v2/`, so large layers upload fine; put a proxy in front only if you want limits.
- TLS comes from your reverse proxy, as with the rest of dnfrepo; set `TRUSTED_PROXIES` so `ips` mode sees client addresses. Moving an existing registry: [docs/registry-cutover.md](docs/registry-cutover.md).

### Download offload

With the `S3_*` settings, dnfrepo can send clients to an S3-compatible bucket (Cloudflare R2, MinIO, AWS S3) for packages and image layers, so the bytes do not use your own connection. Local disk stays the source of truth: the bucket holds copies and can be emptied or turned off at any time.

- **Off by default.** Turn on *Offload downloads* per repo (Access tab) or per image. Existing files are then copied in the background, one at a time and without a bandwidth limit, so enable large repos one by one.
- **Access rules still apply.** dnfrepo checks access, then redirects to a signed URL. Anyone holding that URL can use it for up to 15 minutes. **Keep the bucket private** (no public access or `r2.dev` URL), or the rules can be bypassed.
- Only `.rpm`, `.deb` and image layers of at least 1 MiB move. Metadata, manifests and small files are always served here, as is anything not copied yet.
- The bucket is checked every minute; while it is unreachable everything is served here. Clients can be sent to a failed bucket for up to about a minute.
- Copies nothing uses any more are deleted after a day, including when you turn offload off.
- The API key needs object read, write, delete and list on that one bucket.
- **Do not host the bucket on dnfrepo's own hostname or a subdomain of it** (dnfrepo on `example.org`, bucket on `s3.example.org`): docker and podman would then send their dnfrepo credentials to the bucket server too. R2 and AWS hostnames are fine.
- To test a bucket before using it, set the `S3_*` variables and run `DNFREPO_TEST_S3=1 go test ./internal/offload -run TestLiveBucket -v`. It uploads, downloads and deletes one 40 MiB object, and fails if the bucket is public.

### Image mirrors

Follow an upstream image tag, like a GitHub source follows releases. On the Registry page, *Add mirror* takes an upstream reference (`docker.io/plexinc/pms-docker:latest`; a bare `alpine` means `docker.io/library/alpine:latest`), the local name (default: the upstream path), the CPU types to copy and how many versions to keep (default 3).

- **Runs:** when added, a minute after startup and then every 24 h, or *Check now*. A run asks upstream for the tag's digest; unchanged (and the local tag still points at the last copy) means nothing is downloaded. A changed tag is downloaded into `<DATA_DIR>/image-staging`, each layer checked against its sha256, then imported. Pushes pause only for that local import, never for the download.
- **Tags:** each copy moves the local tag (same name as upstream's) and adds a dated tag `<tag>-YYYYMMDD` (`-2`, `-3` for more copies the same UTC day). Only the newest N dated tags this mirror created are kept; older ones are untagged and freed at the next garbage collection. Tags you pushed yourself are never pruned, but the mirror owns its moving tag: a push over it is replaced at the next run.
- **CPU types:** *Load platforms* lists what upstream publishes. None selected (or all) copies the image exactly, attestations included, so the digest matches upstream. A subset gets a new index without attestations. If a selected type disappears upstream, the run fails and the previous copy stays.
- **Credentials:** optional upstream username and token (needs `SECRET_KEY`; sealed, never shown again). A new image from a mirror with credentials starts in `users` mode with nobody granted, so a private image is not served until you open it. Without credentials it starts public and unlisted. Existing access settings are never changed.
- Docker Hub's token sign-in, ghcr.io and other v2 registries work. Not copied: Docker schema1 images, cosign signature tags, referrers. Removing a mirror keeps the local image.

Helm: `registry.enabled=true`, plus `registry.host` and `registry.hostPath` (or `existingClaim`). It adds the registry hostname to the Ingress.

### Use with k3s

k3s reads `/etc/rancher/k3s/registries.yaml` at startup. Create it on **every node** that runs pods, servers included, then restart k3s there one node at a time (`systemctl restart k3s`, or `k3s-agent` on agents). See the k3s docs for [private registries](https://docs.k3s.io/installation/private-registry) and the [embedded registry mirror](https://docs.k3s.io/installation/registry-mirror).

**Pull your own images.** Public images need no setup: use `registry.example.org/team/app:tag` in the pod spec. For an image in `users` mode, create a repo user, grant it on the image's page, and give the pod a pull secret:

```
kubectl create secret docker-registry dnfrepo-pull --docker-server=registry.example.org \
  --docker-username=k3s --docker-password=<repo user token>
# pod spec:  imagePullSecrets: [{name: dnfrepo-pull}]
```

To give a whole node access instead, put the login in `registries.yaml`. The file then holds a token, so `chmod 600` it. Do not combine this with the mirror setup below (see the warning there).

```yaml
configs:
  "registry.example.org":
    auth:
      username: k3s
      password: <repo user token>
```

**Serve Docker Hub and other upstream images from dnfrepo.** Pod specs stay as they are (`image: alpine:3.20`); k3s asks dnfrepo first and falls back to the upstream registry when dnfrepo does not have the image.

1. On the Registry page, *Add mirror* for each image and tag, and set the local name to the full upstream name: `docker.io/library/alpine`, `quay.io/prometheus/busybox`. The default local name leaves out the registry, and then images with the same path on two registries would be mixed up.
2. On each node:

```yaml
mirrors:
  docker.io:
    endpoint: ["https://registry.example.org"]
    rewrite:
      "^(.*)$": "docker.io/$1"
  quay.io:
    endpoint: ["https://registry.example.org"]
    rewrite:
      "^(.*)$": "quay.io/$1"
```

- **Do not add a `configs` login for the mirror hostname.** k3s would send it for every image dnfrepo does not have, each one counts as a failed login, and a single fallback pull is enough to block that client address for 5 minutes. Keep mirrored images `public` (they can stay unlisted) or `ips`, and use pull secrets for private images.
- Only images you added as mirrors are served; dnfrepo does not fetch others on demand. A mirrored tag can be up to 24 h behind upstream.
- Pods pinned to a digest (`image@sha256:...`) only match if the mirror copies all CPU types. Otherwise they fall back to upstream.
- If dnfrepo runs in the same cluster, do not host its own image, or the images it needs to start, only in dnfrepo.

**Share images between nodes.** Set `embedded-registry: true` in `/etc/rancher/k3s/config.yaml` on the servers. Nodes then copy images from each other before asking dnfrepo or upstream, for every registry listed under `mirrors:`. Nodes must reach each other on TCP 5001 and 6443.

- dnfrepo cannot push into it: the embedded registry is read-only. An image gets in when any node pulls it (from dnfrepo, for example), or when you load a `docker save` archive on a node: `k3s ctr -n k8s.io images import app.tar`. The archive's image name must use a registry listed under `mirrors:`.
- Leave registries where you push over the same tag (such as `dev`) out of `mirrors:`, or deploy by SHA tag. A node can get an old copy of that tag from another node. k3s only exempts `latest`.
- Any node can get any shared image without credentials, including private ones.

If a pull fails, the pod event often shows only the last registry tried. The full story is in `/var/lib/rancher/k3s/agent/containerd/containerd.log` on that node.

## Security scanning

dnfrepo runs your scanner as a command and records what it says; it has no built-in vulnerability database. Set `SCAN_COMMAND` for packages and/or `IMAGE_SCAN_COMMAND` for container images. The scanner CLI must be inside the container: build an image `FROM` dnfrepo that adds it, or mount it in. Pass its server URL and token through environment variables; dnfrepo never stores them. Helm: add these with `extraEnv` (commented example in `charts/dnfrepo/values.yaml`). API: [docs/api.md](docs/api.md#security-scanning); design: [docs/superpowers/specs/2026-12-01-security-scanning-design.md](docs/superpowers/specs/2026-12-01-security-scanning-design.md).

- **When:** every package that enters a repo (upload, GitHub/Plex source, mirror sync, cache fill) and every image tag that is pushed or mirrored is queued and scanned in the background, one at a time. Results are kept per content digest, so a promoted copy shares its result and identical content is scanned once. **Rescan** (per package, per repo, per tag) re-checks it, e.g. after new CVEs are published.
- **Result:** exit 0 is *passed*, any other exit is *findings*, and a scanner that can't start or times out is *scan error*. The last 64 KiB of output is shown in the UI (click the badge).
- **Per repo (Scanning tab):**
  - *Block ingest* (first stage): new packages are scanned before they are placed and refused if they don't pass. An upload gets HTTP 422; a sync or cache fill skips that package and logs `scan-rejected`.
  - *Block promotion* (later stages): a package is promoted in only once its scan passed; otherwise the promotion is refused (409) and names the packages that are pending, failed or unscanned.
- Images are recorded, never blocked.

Examples (the exact flags depend on your scanner version; make it exit non-zero on the findings you care about):

```sh
# JFrog Xray via the JFrog CLI (reads JF_URL and JF_ACCESS_TOKEN)
SCAN_COMMAND='jf scan {file} --fail=true'
# Black Duck Detect (reads BLACKDUCK_URL and BLACKDUCK_API_TOKEN); fails on policy violations
SCAN_COMMAND='/opt/detect/detect.sh --detect.tools=BINARY_SCAN --detect.binary.scan.file.path={file} --detect.policy.check.fail.on.severities=BLOCKER,CRITICAL'
IMAGE_SCAN_COMMAND='/opt/detect/detect.sh --detect.tools=DOCKER --detect.docker.tar={file} --detect.policy.check.fail.on.severities=BLOCKER,CRITICAL'
# Trivy, offline-friendly
IMAGE_SCAN_COMMAND='trivy image --input {file} --exit-code 1 --severity HIGH,CRITICAL'
```

`{file}` is always passed as one argument. Use double quotes to group words that contain spaces; to use shell features, run `sh -c "..." {file}` and refer to the file as `$0`. For an image index (multi-platform), the archive holds the first platform's image.

## Mirror repos

A mirror is an empty first-stage repo that copies an upstream dnf repo. Give it a base URL, or a `.repo` file (its text or its URL) and pick a section. A URL with `$releasever`, `$basearch` or `$arch` makes a [meta repo](#meta-repos-one-mirror-many-releases); any other variable is filled in once, when you save. A metalink or mirrorlist is resolved to its first URL then. Only the first `gpgkey` URL of a `.repo` section is used. Fedora example: one meta repo each for `fedora` and `updates`, synced on the schedule you test against.

- **Filters:** architectures, include/exclude globs on package name, and keep-latest N versions.
- **Schedule:** manual, daily, weekly or monthly, with a time and time zone. A schedule missed while the service was down runs once at startup. Sync now runs on demand.
- **Signature:** optionally verify upstream metadata with a GPG key. The mirror re-signs its own metadata with the instance key, so clients use this server's `/gpg.key`.
- **Credentials:** optional username and token for the upstream, stored sealed with `SECRET_KEY` and never returned by the API.
- **Batches:** every sync is a numbered batch. A batch can be promoted to the next stage as a unit, and again from each later stage it reaches.
- **First sync:** a sync publishes only when it is fully downloaded and verified, so a big repo shows nothing until the whole first sync finishes. A sync stops after 6 hours, so a very large first sync may take more than one run; files already staged and verified are reused, not downloaded again. If a sync published but its metadata rebuild failed, the next sync retries the rebuild even when nothing new is upstream. Syncs are additive: upstream deletions are not mirrored, and a package you delete by hand comes back at the next sync.
- **Disk:** the mirror's size and the staging directory (`<DATA_DIR>/mirror-staging`) are the operator's concern. Staging is removed only when the repo is deleted or the release destroyed. Internal and private upstream URLs are allowed (admins are trusted).
- **Editing:** saving replaces every field except the credentials and the mode (both kept when omitted). Incremental `createrepo_c --update` exists but is off (no measured speedup). Frozen snapshot URLs are not supported yet (see `docs/TODO.md`).

### Meta repos: one mirror, many releases

Import a `.repo` file (or type a URL) that uses `$releasever`, `$basearch` or `$arch` and give the values you want, for example `44 45`. The repo becomes a **meta repo**, with a normal repo behind it for each release and architecture (`protonvpn-44`, `protonvpn-45`).

- **Clients** use one file for all releases, `/r/protonvpn/protonvpn.repo`, with `baseurl=<BASE_URL>/r/protonvpn/$releasever/` (plus `$basearch/` when upstream uses it). After an OS upgrade a host moves to its new release by itself. The file sets `skip_if_unavailable=1`, so a release you have not added yet gives a warning instead of failing every `dnf` command; the same goes for this server being down.
- **Add a release or architecture** on the Releases tab. Upstream is checked first, and nothing is created for a release it does not have.
- **Settings** (access, credentials, filters, schedule, retention, scanning, offload) are set on the meta repo and apply to every release, at `/r/protonvpn/44/` and `/r/protonvpn-44/` alike. An arches filter is refused when the URL varies by architecture.
- **Destroy** a release, an architecture or one pair to delete its packages, metadata, staged downloads and history; the meta repo's activity log records it. Refused while it syncs or is linked to a promotion stage. Delete the meta repo itself once it has no releases.
- rpm only. Mirrors saved before v1.7.0 kept only the filled-in URL: import them again to get a meta repo.

### Cache mode (pull-through)

Set the mirror's mode to `cache` to store only what hosts actually download. The schedule (or "Refresh index") fetches upstream's index and verifies it as a sync would (signature, then every index file's sha256), but downloads no packages. rpm repos serve upstream's `repodata/` files as they are, with `repomd.xml` re-signed by this server; deb repos regenerate the signed archive from upstream's indexes. Hosts therefore see every upstream package.

- **First request:** a package not stored yet streams from upstream to the host while it is saved; it is kept only if its size, sha256 and header match the index. If the host disconnects, the download still finishes and is kept. A second host asking during that download is proxied from upstream directly. Upstream unreachable and not cached: `502`.
- **Retention:** the same limit as other repos (repo keep, per-name overrides, mirror `keep_latest`; the smallest positive wins), per name and arch, but ranked by `last_pulled` (updated on every download) instead of version. Purging removes only the local file; the package stays downloadable. A refresh also drops cached packages upstream no longer lists.
- **Limits:** include/exclude filters do not apply (rpm arches too; deb arches pick which indexes are published). The mode can only change while the repo has no packages. Metadata rebuilds do nothing for cache repos, so upstream's index is never replaced by the cached subset.

## apt/deb repos

Pick **deb (apt)** when creating a repo (API: `kind:"deb"`). A deb repo has one **suite** (default: the slug), one or more **components** (default `main`, fixed at creation) and **architectures** (default `amd64 arm64`, at least one real one). Packages of arch `all` appear in every arch's index. The kind cannot change, and a pipeline never mixes rpm and deb repos.

- **Own packages:** upload `.deb` files to a first-stage repo. The filename must be `<Package>_<version without epoch>_<Arch>.deb`; the control data inside the file is authoritative. GitHub release `.deb` assets work as sources; Plex is rpm-only.
- **Promotion:** a package can only be promoted into a deb stage that accepts its component and architecture (`all` always passes); otherwise the whole promotion is rejected with 409. Suite names may differ per stage.
- **Retention:** per (name, arch) with dpkg version ordering.
- **Mirrors:** a mirror of a Debian/Ubuntu suite takes the archive base URL, suite, components and architectures, and optionally an armored GPG key (with `require_signature`). It verifies `InRelease`, or `Release` plus `Release.gpg` (one valid signature from any key in the file suffices), and checks each index and package against the hashes in `Release`. Signed-by-this-server metadata replaces the upstream signatures, as for rpm mirrors.
- **Import:** instead of typing those, give a deb822 `.sources` file (its text or its URL) or a PPA (`ppa:user/ppa-name`) and pick a suite; the form is filled in for you to check. For a PPA the key comes from Launchpad, and the suites are Ubuntu's supported releases, whether or not the PPA has packages for each. A `Signed-By` that is a file path cannot be read, so paste that key yourself. One-line `deb ...` entries are not supported.
- **Metadata:** `Packages`, `Packages.gz`, `Release`, `Release.gpg` and `InRelease` are generated in pure Go and swapped atomically (`dists.<gen>/` plus a symlink). `Release` has no `Valid-Until`. Changing a repo's architectures affects only future uploads, promotions and indexing.
- **Not supported:** `Sources`, `Contents`, `by-hash`, i18n translations, `.udeb`.

Client setup:

```
curl -fsS https://repo.example.org/gpg.key | sudo tee /etc/apt/keyrings/dnfrepo.asc
echo "deb [signed-by=/etc/apt/keyrings/dnfrepo.asc] https://repo.example.org/r/<slug>/ <suite> main" | sudo tee /etc/apt/sources.list.d/<slug>.list
sudo apt update
```

The repo's browse page shows the exact lines. `users`-mode repos need an `/etc/apt/auth.conf.d/` entry with the repo user and token.

## Client setup (rpm)

```
sudo dnf config-manager addrepo --from-repofile=https://repo.example.org/r/<slug>/<slug>.repo
```

`users`-mode `.repo` files contain `username=YOUR_USERNAME` / `password=YOUR_TOKEN` placeholders. The Repo users page can download one with a new user's credentials filled in.

## Development

```
podman run -d --rm -p 5433:5432 -e POSTGRES_PASSWORD=pw postgres:17-alpine
export DNFREPO_TEST_DSN=postgres://postgres:pw@localhost:5433/postgres
go test ./...                       # DB tests skip when the variable is unset
cd web && npm install && npm test && npm run build   # builds web/dist, embedded into the binary
```

Requires `createrepo_c` on `PATH` for the publish tests and for running the service outside the container.

## API

Scripts authenticate with an admin API token (`Authorization: Bearer dnfr_...`, created on the API tokens page). Full reference for upload, delete, promote, mirrors and scanning, with examples and error codes: [docs/api.md](docs/api.md). The admin UI uses the session cookie instead, and its state-changing requests need the header `X-Requested-With: dnfrepo`. Public routes: `GET /api/auth/methods`, `GET /api/auth/oidc/login` and `/callback`, `POST /api/auth/local`.

| | |
|---|---|
| `GET /api/auth/oidc/login` `callback`; `POST /api/auth/local`; `GET /api/auth/me`; `POST /api/auth/logout` | admin sign-in (OIDC, or local when `ADMIN_EMAIL`/`ADMIN_PASSWORD` set) |
| `GET/POST /api/auth/tokens`, `DELETE /api/auth/tokens/{id}` | admin API tokens (browser session only) |
| `GET/POST /api/repos`, `GET/PATCH/DELETE /api/repos/{slug}`, `PUT .../ips`, `PUT .../previous`, `GET/PUT .../users` | repos, pipeline links, access |
| `GET/POST /api/repos/{slug}/packages` (multipart `file`), `DELETE .../packages/{filename}` | packages |
| `POST /api/repos/{slug}/promote` `{"filenames":["foo-1.rpm","bar-2.rpm"]}` or `{"batch":12}` | promote to the next stage |
| `POST /api/mirror/parse-repo`, `GET/PUT/DELETE /api/repos/{slug}/mirror`, `POST .../mirror/sync`, `GET .../batches` | mirror repos (see docs/api.md) |
| `GET/POST /api/repos/{slug}/sources`, `DELETE /api/sources/{id}`, `POST /api/sources/{id}/run` | sources |
| `GET /api/sources/github` | `{"rate_limited":3,"token":false}`: GitHub sources refused for too many requests at their last check, and whether `GITHUB_TOKEN` is set |
| `GET/POST /api/repo-users`, `DELETE /api/repo-users/{id}` | repo users and tokens |
| `PUT /api/repos/{slug}/keep` `{"keep":3,"overrides":{"plexmediaserver":10}}` | set retention limits and purge now (returns the purged filenames) |
| `POST /api/dedup` | hardlink identical rpms across all repos (returns `linked`, `bytes_saved`, `skipped`) |
| `GET /api/repos/{slug}/audit` | activity log (newest 100) |
| `GET /api/registry/repos`; `GET/PUT/DELETE /api/registry/repo?name=`; `DELETE /api/registry/tag?name=&tag=` | registry images: list, settings (`listed`, `auto_latest`, `offload`, `mode`, `ips`, `user_ids`; PUT replaces them all), delete image or tag |
| `GET/POST /api/registry/gc` | registry garbage collection status / run |
| `GET/POST /api/registry/push-tokens`, `DELETE .../push-tokens/{id}` | registry push tokens |
| `GET /api/public/registry/repos`, `GET /api/public/registry/repo?name=` | public, read-only list of Listed images (no auth) |
| `GET/POST /api/registry/mirrors`, `PUT/DELETE .../mirrors/{id}`, `POST .../mirrors/{id}/run`, `POST .../mirrors/inspect`, `POST .../mirrors/tags` | registry image mirrors (see docs/api.md) |
| `GET /api/offload` | download bucket: enabled, healthy, last error, and pending/ready/failed counts and bytes. Per repo: `PATCH /api/repos/{slug}` `{"offload":true}` |
| `GET /api/version` | running version and build, e.g. `{"version":"v1.4.0 (build 27ac652)"}` |
| `GET /api/scan` | which kinds are scanned: `{"packages":true,"images":false}` |
| `GET /api/scans/{digest}` | one scan: status, scanner output, time. `{digest}` is `sha256:<hex>` (package sha256 or image manifest digest) |
| `POST /api/repos/{slug}/scan` | rescan every package in the repo, or one with `{"filename": "..."}` |
| `POST /api/registry/scan?name=&tag=` | rescan an image tag |
| `PATCH /api/repos/{slug}` | also takes `scan_block_ingest` and `scan_block_promotion` |
| `GET /api/usage` | bytes per repo and how much is hardlinked (deduped), plus the total and its real on-disk size |
| `GET /gpg.key`, `GET /healthz` | instance signing key; liveness check (always `ok` while the process runs) |
| `GET /readyz` | readiness check: 503 when `DATA_DIR` can't be written within 2 s (e.g. the NFS server is down); use it for the readiness probe, not liveness |
