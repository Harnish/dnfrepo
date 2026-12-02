# Security scanning (design)

## Intent

Let an admin run an existing scanner (JFrog Xray via `jf scan`, Black Duck Detect, Trivy, Grype…) on every package and container image dnfrepo stores, see the result, and optionally keep failing packages out of a repo. dnfrepo has no vulnerability database of its own.

## Decisions

- **Integration is a command hook.** `SCAN_COMMAND` / `IMAGE_SCAN_COMMAND` are argv templates run without a shell (double quotes group words); `{file}` is always one argument, so filenames cannot inject. Exit 0 = `pass`, non-zero = `fail`, can't start or `SCAN_TIMEOUT` = `error`. The last 64 KiB of output is kept. No vendor API clients: one mechanism covers every scanner, and credentials stay in the scanner's own env.
- **Results are keyed by content digest** (`scans.digest` = `sha256:<hex>` of a package file or an image manifest). A promoted or deduped copy shares the result; identical content is scanned once.
- **When:** every new package (upload, source, mirror sync, cache fill) and every tag push or image-mirror import is queued; a single background worker drains `pending` rows (5-minute tick plus a kick). The queue lives in Postgres, so restarts resume it. Rescan per package, repo or tag.
- **Images** are exported as a `docker save`-style tar (first platform of an index) so scanners need no daemon or registry login. `Registry.OnPush` fires for tag PUTs and `Import`, not digest pushes.
- **Blocking is per repo:**
  - `scan_block_ingest` (first stages): scanned synchronously before placement, under the repo lock. Upload → 422; batch skips the file with audit `scan-rejected`; an all-rejected batch errors. A cached pass/fail is reused.
  - `scan_block_promotion` (later stages): only `pass` enters; otherwise 409 naming the packages; unscanned ones get queued.
  - Images are record-only.

## Anti-goals / ceilings

No built-in CVE data or severity parsing (the exit code is the policy). One scan at a time. A blocking scan holds the repo lock, so a slow scanner delays that repo's writes. Mirrors re-download rejected packages each sync. Multi-platform images: first platform only. See `docs/TODO.md`.
