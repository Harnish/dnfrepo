# Meta repos: one mirror, many releases (design)

Status: approved 2026-12-28.

## Intent

An upstream `.repo` file with `$releasever` or `$basearch` describes a family of repos, but a mirror of it today covers one release and forgets the variables. When Fedora 46 comes out, the admin should be able to open the existing mirror, add `46`, and have it running, and later destroy 44 to get its disk space back.

## Goals

- Importing a mirror whose URL uses `$releasever`, `$basearch` or `$arch` creates a meta repo.
- Add a release or an architecture by typing its value.
- Destroy a release or an architecture: packages, metadata and records are purged.
- Clients use one `.repo` file for the whole family and follow their own OS upgrade.

## Non-goals

- Deb repos. Apt has no `$releasever`; the suite plays that role.
- Converting existing mirrors. Their variables were never stored, so they must be imported again.
- Detecting new releases or removing old ones automatically.

## Anti-goals

- A release's direct URL must never be a way around the meta repo's access rules.
- A failed "add" must not leave a half-made repo behind.

## Approaches

1. **One client URL for the family (chosen by the user).** `baseurl=<BASE_URL>/r/protonvpn/$releasever/`. Upgraded machines need no change. Costs a routing step in front of the existing repo handler.
2. **Group in the admin UI only.** Less to build, but each upgraded machine needs a new `.repo` file. Rejected.

For storage (author's call): a meta repo is a row in `repos` plus a template row, and each release is a normal `repos` row that points to it. Signing, sync, cache mode, retention, scanning, offload and promotion then work on releases unchanged. The alternative, one repo holding all releases in subdirectories, would touch every one of those.

## How it behaves

### Import

1. Create an rpm mirror repo, for example `protonvpn`, and paste the `.repo` text or URL, as today. An upstream URL typed with variables works the same way.
2. If the chosen section's URL uses a release or architecture variable, the form asks for one or more values, for example `44 45`.
3. Saving turns `protonvpn` into a meta repo and creates `protonvpn-44` and `protonvpn-45`, which start syncing.

`$arch` and `$basearch` both count as the architecture. Any other variable gets one fixed value for the whole meta repo. A URL without release or architecture variables stays a plain mirror.

### Client URLs

| Upstream uses | Client `baseurl` |
|---|---|
| `$releasever` | `/r/protonvpn/$releasever/` |
| `$basearch` | `/r/protonvpn/$basearch/` |
| both | `/r/protonvpn/$releasever/$basearch/` |

The file is `/r/protonvpn/protonvpn.repo`. `/r/protonvpn/` lists the available releases. A release's own URL, `/r/protonvpn-44/`, also works, for pinning or promotion. Underscores are not allowed in slugs, so `x86_64` becomes `x86-64` there only.

The meta `.repo` sets `skip_if_unavailable=1`. Without it, a machine upgraded to 46 before 46 is added here would have every `dnf` command fail, not just this repo.

### Add a release or architecture

- *Add release* takes a value and, when architectures are in use, which ones to create (default: all in use). *Add architecture* is the mirror image.
- The upstream index is fetched first. If upstream does not have that release, the admin gets that message and nothing is created. With several architectures, only the ones that exist upstream are created, and the rest are reported.
- The new release takes all settings from the meta repo and starts its first sync, or index refresh in cache mode.

### Settings

- Access (mode, IPs, users) is set on the meta repo and applies to every release through both URLs.
- Mirror settings (credentials, filters, schedule, retention, sync or cache, scanning, offload) are edited on the meta repo and applied to every release. On a release they are shown read-only. The sync/cache mode can change only while no release has packages.
- A pasted GPG key is used for every release. Otherwise the key is fetched per release, since its URL may contain `$releasever`.

### Destroy

- Destroy one release, one architecture, or a single release and architecture pair. The confirmation names what goes and its size.
- It removes package files, metadata, cached index entries, leftover staged downloads and database records. A file shared with another repo by dedup stays there. Bucket copies that nothing else uses are removed by the offload worker after its usual grace period.
- It is refused while a release is syncing or while it is linked to a promotion stage. For a group, all releases are checked before any is removed.
- The meta repo's audit log records who destroyed what, since the release's own log goes with it.
- The meta repo stays, even when empty, and a destroyed release can be added again. The meta repo itself can be deleted only once it has no releases.
- Only signed-in admins and admin API tokens can add or destroy, as with every other repo change.

## Rules for the builder

- The meta URL resolves to a release before the file handler runs. The access check always uses the meta repo's rules, on both URLs.
- Meta repos refuse uploads, sources, sync and pipeline links.
- Destroy takes the pipeline's per-repo lock, so a running cache download cannot write files back.
- Release and architecture values match `^[A-Za-z0-9][A-Za-z0-9._]*$`. A generated slug that is already taken is an error.
- The template keeps the raw URL and gpgkey URL. The credential stays sealed and is never returned.
- Upstream checks use the existing fetch code, with redacted URLs in errors.
- New numbered migration; existing repos and mirrors are unaffected.

## Testing

- Store and API: import, add, destroy, refusal cases, settings reaching every release.
- Serving: both URLs enforce the meta repo's access in public, ips and users mode.
- Destroy during a cache download leaves no files.
- By hand: a real ProtonVPN import with 44, then add 45, a `dnf` client using the one `.repo` file, then destroy 44.

## Left to the builder

Table and field names, API paths, UI layout and wording.
