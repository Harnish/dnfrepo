# S3 download offload (design)

Status: draft, awaiting review.

## Intent

Let clients download packages and image layers straight from an S3-compatible bucket (first target: Cloudflare R2), so the bytes do not leave through the server's own connection. dnfrepo still decides who may download what.

Local disk stays the source of truth. The bucket holds copies and can be emptied or switched off at any time without losing anything.

## How a download works

1. The request passes the existing access check (repo guard, or registry `Policy`). Nothing about access changes.
2. If the file is eligible, dnfrepo answers with a redirect to a presigned `GET` URL valid for 15 minutes.
3. Otherwise it serves the local file exactly as today.

A file is eligible when all of these hold:

- offload is configured, and the bucket passed its last health check;
- the repo or image has offload turned on;
- the object is recorded as uploaded (`ready`);
- the client is not in `S3_LOCAL_CIDRS`;
- the request is a `GET`. A presigned URL is bound to its method, so `HEAD` is answered locally.

## Decisions

- **Redirect, never proxy.** Reading from the bucket and relaying the bytes would use the same uplink this feature exists to avoid.
- **Copy, not replacement.** Hardlink dedup, promotion, the atomic metadata swap, `createrepo_c`, scanning and registry GC all need a real filesystem and stay unchanged.
- **Objects are keyed by content:** `<S3_PREFIX>sha256/<first 2 hex>/<hex>`. Packages and image layers share one keyspace, so promoted, deduped and shared content is uploaded once. Objects never change.
- **Opt-in per repo and per image,** off by default. Turning it on queues existing content; there is no cutover.
- **Only large, immutable files move:** `.rpm`, `.deb` and image layers of at least 1 MiB. Below that, the extra round trip costs more than it saves. `repodata`, apt `dists`, image manifests and configs, browse pages, feeds and `.repo` files are always served locally.
- **The bucket must be private.** No public access or `r2.dev` URL, or the access rules can be bypassed.
- **Client library:** `minio-go` (new dependency), for presigning, multipart upload and listing against any S3-compatible service.

## Configuration

| Variable | Meaning |
|---|---|
| `S3_ENDPOINT` | e.g. `https://<account>.r2.cloudflarestorage.com`; must be `https`. Unset disables the feature |
| `S3_BUCKET` | bucket name |
| `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` | credentials limited to this bucket (object read, write, delete, list) |
| `S3_REGION` | default `auto` (R2) |
| `S3_PREFIX` | optional key prefix |
| `S3_LOCAL_CIDRS` | optional, comma-separated; these clients are always served locally |

Setting only some of the required values is a startup error. An unreachable bucket is not: the server starts and serves locally. The secret key and presigned URLs are never logged or returned by the API.

## Data model (migration 015)

- `repos.offload`, `registry_repos.offload`: `boolean NOT NULL DEFAULT false`.
- `offload_objects`: `sha256` (primary key), `size`, `status` (`pending`, `ready`, `error`), `error`, `uploaded_at`, `unwanted_since`.

## Components

- **`internal/offload`**: bucket client, worker, and `URL(ctx, sha256, filename, clientIP) (string, bool)`, the single place that decides whether to redirect. A nil service means disabled, as in `scan`.
- **`serve`**: one shared helper replaces the final "open and serve" step for rpm, deb and cache packages, and tries `offload.URL` first. It looks up the package's sha256 by repo and filename. The presigned URL sets a `Content-Disposition` filename so browser downloads keep their name.
- **`registry`**: a Distribution storage middleware that overrides `RedirectURL`. Distribution calls it for blob requests after its access check and after confirming that the blob is linked to that image.
- **API and UI**: an "Offload downloads" checkbox per repo and image, and `GET /api/offload` with health plus pending, ready and error counts and bytes.

### Cache mirrors

A redirected pull still updates `packages.last_pulled`, or retention would purge popular packages. A cache miss is filled from upstream and served locally as today; the new file is then queued.

## Worker

The queue is in Postgres, so restarts resume it. New packages and pushed or imported tags kick the worker; it also ticks every 5 minutes. For images it walks every platform of an index, not only the first.

- **Upload:** one at a time. Hash the local file first and refuse it on a mismatch; mark it `ready` only after the upload completes and the stored size matches. Failures become `error` and are retried on a later tick.
- **Health check:** every minute. On failure all redirects stop and files are served locally until it recovers.
- **Daily reconcile:** list the bucket under the prefix. Rows whose object is missing go back to `pending`. Objects nothing wants any more are deleted.
- **Unwanted** means no offload-enabled repo or image references the content. It is deleted 24 hours after it was first seen unwanted, so in-flight downloads finish. This covers retention purges, deletes, registry GC, and turning offload off.
- If any listing of repos or images fails, that run deletes nothing.

Deletion touches only keys that match the `sha256/` layout under `S3_PREFIX`.

## Security notes

- A presigned URL works for anyone who has it until it expires, including in `users` and `ips` repos. Revoking access stops new URLs at once; issued ones last up to 15 minutes.
- Clients must not send their dnfrepo credentials to the bucket host. The main clients should drop them on a cross-host redirect; the tests below confirm it.
- Content leaves the server: enabling offload stores that repo's packages with the bucket provider. The UI says so next to the checkbox.

## Deployment prerequisite for `S3_LOCAL_CIDRS`

In the current k3s setup, Traefik's service uses `externalTrafficPolicy: Cluster`, and the registry log shows clients as `10.42.0.x` instead of their real address. Until that is fixed (for example with `externalTrafficPolicy: Local`), `S3_LOCAL_CIDRS` cannot tell LAN clients from internet clients and should stay unset. The same problem weakens two existing features: `ips` access mode, and the login throttle, which would treat many clients as one.

Changing the traffic policy affects every service behind Traefik, so it is a separate change.

## Testing

- **Unit:** eligibility rules; config validation; key layout; no redirect for a denied request, `HEAD`, a local CIDR, an unhealthy bucket or a pending object.
- **Worker,** against an in-process fake S3 server: upload, hash mismatch, retry, reconcile, delayed deletion, and no deletion after a failed listing.
- **Registry:** a multi-platform image has all its layers offloaded; a private image never redirects an anonymous caller.
- **Manual, against a real R2 bucket before release:** `dnf`, `apt`, `docker` and `podman`, each on a public and a `users` repo or image; a resumed (range) download; the download filename; and a check that no credentials reach the bucket host.

## Build order

1. Config, migration, `internal/offload` client and worker.
2. Package redirects (`serve`) with API and UI.
3. Registry redirects.
4. Reconcile and deletion.
5. README, then the manual client tests.

## Anti-goals and ceilings

- Does not free local disk space: offloaded content is stored twice.
- No upload bandwidth limit. The first upload of a large repo can fill the uplink; enable repos one at a time.
- No CDN caching or custom domain: R2 presigned URLs work only on its S3 hostname.
- If the bucket fails between health checks, clients can be redirected to it for up to about a minute and must retry.
- One bucket per server.
