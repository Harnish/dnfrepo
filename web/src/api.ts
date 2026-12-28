export class ApiError extends Error {
  constructor(public status: number, message: string, public data: Record<string, unknown> = {}) {
    super(message)
  }
}

export type Mode = 'public' | 'ips' | 'users'
export type Kind = 'rpm' | 'deb'
export interface Repo { slug: string; name: string; kind: Kind; mode: Mode; previous: string | null; ips: string[]; keep: number; keep_overrides: Record<string, number>; scan_block_ingest: boolean; scan_block_promotion: boolean; offload: boolean; suite?: string; components?: string[]; arches?: string[]; /** Set on a meta repo: the URL variables its releases are picked by. */ meta_vars?: string[]; /** Set on a release: its meta repo. */ meta?: string; release?: string; arch?: string }
export interface ReleaseResult { slug?: string; release: string; arch: string; error?: string }
/** bytes: all files; deduped: the part hardlinked to another file. total.disk counts each file once. */
export interface Usage { repos: Record<string, { bytes: number; deduped: number }>; total: { bytes: number; disk: number } }
export interface OffloadCount { count: number; bytes: number }
export interface OffloadStatus { enabled: boolean; healthy: boolean; error: string; pending: OffloadCount; ready: OffloadCount; failed: OffloadCount }
/** '' = never scanned. fail = the scanner reported findings; error = it could not run. */
export type ScanStatus = '' | 'pending' | 'pass' | 'fail' | 'error'
export interface ScanResult { digest: string; kind: 'package' | 'image'; image: string; status: ScanStatus; output: string; scanned_at: string | null }
export interface Pkg { filename: string; name: string; version: string; release: string; arch: string; sha256: string; size: number; component?: string; added_at: string; last_pulled: string; origin_batch_id: number | null; scan: ScanStatus; source: string }
export interface Source { id: number; kind: 'github' | 'plex'; spec: string; last_run: string | null; last_status: string; last_error: string }
/** rate_limited: sources GitHub refused for too many requests. token: GITHUB_TOKEN is set. */
export interface GitHubStatus { rate_limited: number; token: boolean }
export interface RepoUser { id: number; name: string; revoked: boolean }
export interface AuditEvent { id: number; actor: string; action: string; detail: string; at: string }
export interface ApiToken { id: number; name: string; created_by: string; created_at: string }
export interface PromoteResult { to: string; promoted: string[]; skipped: string[] }

export interface MirrorSchedule { frequency: 'manual' | 'daily' | 'weekly' | 'monthly'; time_of_day: string; timezone: string; weekdays: number[]; day_of_month: number; paused: boolean }
/** sync: download every wanted package on schedule. cache: publish upstream's index, fetch a package on first request. */
export type MirrorMode = 'sync' | 'cache'
export interface Mirror {
  upstream_url: string; username: string; has_credentials: boolean; gpg_key: string; gpg_key_url?: string; require_signature: boolean
  arches: string[]; include: string[]; exclude: string[]; keep_latest: number; schedule: MirrorSchedule
  mode: MirrorMode
  suite?: string; components?: string[]
  state: 'idle' | 'running'; last_run: string | null; last_status: string; last_error: string; next_run: string | null
}
export interface RepoSection { id: string; name: string; url_kind: string; variables: string[]; has_credentials: boolean }
/** One suite a .sources file or PPA offers. key_file: a key path on the client that the server cannot read. */
export interface AptSource { upstream_url: string; suite: string; components: string[]; arches: string[]; gpg_key: string; key_file: string }
export interface Batch { id: number; started_at: string; finished_at: string | null; status: string; added: number; error: string }
/** PUT body. Everything except credentials is replaced, so always send gpg_key, filters and schedule. */
export interface MirrorInput {
  upstream_url?: string; repo_file?: string; section?: string; vars?: Record<string, string>
  username?: string; token?: string; clear_credentials?: boolean
  gpg_key?: string; require_signature?: boolean; arches?: string[]; include?: string[]; exclude?: string[]; keep_latest?: number
  schedule?: MirrorSchedule; suite?: string; components?: string[]; mode?: MirrorMode
}

import type { GCStatus, ImageMirror, PublicRepoRow, PushTokenRow, RegistryRepoDetail, RegistryRepoRow, RegistryTag, UpstreamInfo } from './registry'

let onUnauthorized: () => void = () => {}
export function setUnauthorizedHandler(f: () => void) { onUnauthorized = f }

async function req<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { 'X-Requested-With': 'dnfrepo' }
  let payload: BodyInit | undefined
  if (body instanceof FormData) payload = body
  else if (body !== undefined) { headers['Content-Type'] = 'application/json'; payload = JSON.stringify(body) }
  const res = await fetch(path, { method, headers, body: payload, credentials: 'same-origin' })
  const data = await res.json().catch(() => ({}))
  if (res.status === 401) onUnauthorized()
  if (!res.ok) throw new ApiError(res.status, (data as { error?: string }).error ?? `HTTP ${res.status}`, data as Record<string, unknown>)
  return data as T
}

const e = encodeURIComponent

export const api = {
  me: () => req<{ email: string }>('GET', '/api/auth/me'),
  version: () => req<{ version: string }>('GET', '/api/version'),
  methods: () => req<{ local: boolean }>('GET', '/api/auth/methods'),
  localLogin: (email: string, password: string) => req<unknown>('POST', '/api/auth/local', { email, password }),
  tokens: () => req<ApiToken[]>('GET', '/api/auth/tokens'),
  createToken: (name: string) => req<{ id: number; name: string; token: string }>('POST', '/api/auth/tokens', { name }),
  deleteToken: (id: number) => req<unknown>('DELETE', `/api/auth/tokens/${id}`),
  logout: () => req<unknown>('POST', '/api/auth/logout'),

  repos: () => req<Repo[]>('GET', '/api/repos'),
  usage: () => req<Usage>('GET', '/api/usage'),
  createRepo: (r: { slug: string; name: string; mode: Mode; previous?: string; kind?: Kind; suite?: string; components?: string[]; arches?: string[] }) => req<Repo>('POST', '/api/repos', r),
  updateRepo: (slug: string, r: { name?: string; mode?: Mode; scan_block_ingest?: boolean; scan_block_promotion?: boolean; offload?: boolean }) => req<unknown>('PATCH', `/api/repos/${e(slug)}`, r),
  offload: () => req<OffloadStatus>('GET', '/api/offload'),
  scanConfig: () => req<{ packages: boolean; images: boolean }>('GET', '/api/scan'),
  scanResult: (digest: string) => req<ScanResult>('GET', `/api/scans/${e(digest)}`),
  rescanRepo: (slug: string, filename?: string) => req<{ queued: number }>('POST', `/api/repos/${e(slug)}/scan`, { filename }),
  rescanImage: (name: string, tag: string) => req<unknown>('POST', `/api/registry/scan?name=${e(name)}&tag=${e(tag)}`),
  deleteRepo: (slug: string) => req<unknown>('DELETE', `/api/repos/${e(slug)}`),
  setPrevious: (slug: string, previous: string | null) => req<unknown>('PUT', `/api/repos/${e(slug)}/previous`, { previous }),
  setIPs: (slug: string, ips: string[]) => req<unknown>('PUT', `/api/repos/${e(slug)}/ips`, { ips }),

  packages: (slug: string) => req<Pkg[]>('GET', `/api/repos/${e(slug)}/packages`),
  upload: (slug: string, file: File) => {
    const fd = new FormData()
    fd.append('file', file, file.name)
    return req<Pkg>('POST', `/api/repos/${e(slug)}/packages`, fd)
  },
  deletePackage: (slug: string, filename: string) => req<unknown>('DELETE', `/api/repos/${e(slug)}/packages/${e(filename)}`),
  promote: (slug: string, filenames: string[]) => req<PromoteResult>('POST', `/api/repos/${e(slug)}/promote`, { filenames }),
  setKeep: (slug: string, keep: number, overrides: Record<string, number>) => req<{ purged: string[] }>('PUT', `/api/repos/${e(slug)}/keep`, { keep, overrides }),
  audit: (slug: string) => req<AuditEvent[]>('GET', `/api/repos/${e(slug)}/audit`),

  sources: (slug: string) => req<Source[]>('GET', `/api/repos/${e(slug)}/sources`),
  addSource: (slug: string, kind: string, spec: string) => req<Source>('POST', `/api/repos/${e(slug)}/sources`, { kind, spec }),
  deleteSource: (id: number) => req<unknown>('DELETE', `/api/sources/${id}`),
  githubStatus: () => req<GitHubStatus>('GET', '/api/sources/github'),
  runSource: (id: number) => req<unknown>('POST', `/api/sources/${id}/run`),

  /** ref: a .repo file's text, or its URL. */
  parseRepo: (ref: string) => req<{ sections: RepoSection[] }>('POST', '/api/mirror/parse-repo', { repo_file: ref }),
  /** ref: a .sources file's text, its URL, or ppa:user/name. */
  parseApt: (ref: string) => req<{ sources: AptSource[] }>('POST', '/api/mirror/parse-repo', { repo_file: ref, kind: 'deb' }),
  mirror: (slug: string) => req<Mirror>('GET', `/api/repos/${e(slug)}/mirror`),
  putMirror: (slug: string, body: MirrorInput) => req<Mirror & { created?: ReleaseResult[]; failed?: ReleaseResult[] }>('PUT', `/api/repos/${e(slug)}/mirror`, body),
  /** An empty list means every value already in use. */
  addReleases: (slug: string, releases: string[], arches: string[]) => req<{ created: ReleaseResult[]; failed: ReleaseResult[] }>('POST', `/api/repos/${e(slug)}/releases`, { releases, arches }),
  destroyReleases: (slug: string, w: { release?: string; arch?: string }) => req<{ destroyed: string[] }>('DELETE', `/api/repos/${e(slug)}/releases?${new URLSearchParams(Object.entries(w).filter(([, v]) => v) as [string, string][])}`),
  deleteMirror: (slug: string) => req<unknown>('DELETE', `/api/repos/${e(slug)}/mirror`),
  syncNow: (slug: string) => req<{ status: string }>('POST', `/api/repos/${e(slug)}/mirror/sync`),
  batches: (slug: string) => req<Batch[]>('GET', `/api/repos/${e(slug)}/batches`),
  promoteBatch: (slug: string, batch: number) => req<PromoteResult>('POST', `/api/repos/${e(slug)}/promote`, { batch }),

  repoUsers: () => req<RepoUser[]>('GET', '/api/repo-users'),
  createRepoUser: (name: string) => req<{ id: number; name: string; token: string }>('POST', '/api/repo-users', { name }),
  revokeRepoUser: (id: number) => req<unknown>('DELETE', `/api/repo-users/${id}`),
  registryRepos: () => req<RegistryRepoRow[]>('GET', '/api/registry/repos'),
  registryRepo: (name: string) => req<RegistryRepoDetail>('GET', `/api/registry/repo?name=${e(name)}`),
  setRegistryRepo: (name: string, v: { listed: boolean; auto_latest: boolean; offload: boolean; mode: string; ips: string[]; user_ids: number[] }) => req<unknown>('PUT', `/api/registry/repo?name=${e(name)}`, v),
  deleteRegistryRepo: (name: string) => req<unknown>('DELETE', `/api/registry/repo?name=${e(name)}`),
  deleteRegistryTag: (name: string, tag: string) => req<unknown>('DELETE', `/api/registry/tag?name=${e(name)}&tag=${e(tag)}`),
  startGC: () => req<unknown>('POST', '/api/registry/gc'),
  gcStatus: () => req<GCStatus>('GET', '/api/registry/gc'),
  imageMirrors: () => req<ImageMirror[]>('GET', '/api/registry/mirrors'),
  addImageMirror: (v: { upstream: string; local_name: string; platforms: string[]; keep: number; username?: string; token?: string }) => req<ImageMirror>('POST', '/api/registry/mirrors', v),
  updateImageMirror: (id: number, v: { platforms: string[]; keep: number; username?: string; token?: string }) => req<ImageMirror>('PUT', `/api/registry/mirrors/${id}`, v),
  deleteImageMirror: (id: number) => req<unknown>('DELETE', `/api/registry/mirrors/${id}`),
  runImageMirror: (id: number) => req<unknown>('POST', `/api/registry/mirrors/${id}/run`),
  upstreamTags: (v: { upstream: string; username?: string; token?: string }) => req<{ tags: string[] }>('POST', '/api/registry/mirrors/tags', v),
  inspectUpstream: (v: { id: number } | { upstream: string; username?: string; token?: string }) => req<UpstreamInfo>('POST', '/api/registry/mirrors/inspect', v),
  pushTokens: () => req<PushTokenRow[]>('GET', '/api/registry/push-tokens'),
  createPushToken: (name: string) => req<{ id: number; name: string; token: string }>('POST', '/api/registry/push-tokens', { name }),
  revokePushToken: (id: number) => req<unknown>('DELETE', `/api/registry/push-tokens/${id}`),
  publicRegistryRepos: () => req<PublicRepoRow[]>('GET', '/api/public/registry/repos'),
  publicRegistryRepo: (name: string) => req<{ name: string; tags: RegistryTag[] }>('GET', `/api/public/registry/repo?name=${e(name)}`),

  repoGrants: (slug: string) => req<{ user_ids: number[] }>('GET', `/api/repos/${e(slug)}/users`),
  setRepoGrants: (slug: string, userIds: number[]) => req<unknown>('PUT', `/api/repos/${e(slug)}/users`, { user_ids: userIds }),
}

/** Fetches a users-mode repo's .repo file with the given credentials and fills in the placeholders. */
export async function repoFileWithToken(slug: string, user: string, token: string): Promise<string> {
  const res = await fetch(`/r/${e(slug)}/${e(slug)}.repo`, { headers: { Authorization: 'Basic ' + btoa(`${user}:${token}`) } })
  if (!res.ok) throw new ApiError(res.status, `could not fetch .repo (HTTP ${res.status}); is ${user} granted on ${slug}?`)
  return (await res.text()).replace('YOUR_USERNAME', user).replace('YOUR_TOKEN', token)
}

/** The apt sources.list line for a deb repo; same as the one on the repo's browse page. */
export function sourcesListLine(repo: Pick<Repo, 'slug' | 'suite' | 'components'>, origin: string): string {
  return `deb [signed-by=/etc/apt/keyrings/dnfrepo.asc] ${origin}/r/${repo.slug}/ ${repo.suite} ${(repo.components ?? []).join(' ')}`
}

export function download(filename: string, text: string) {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([text], { type: 'text/plain' }))
  a.download = filename
  a.click()
  URL.revokeObjectURL(a.href)
}

export function fmtSize(n: number): string {
  if (n >= 1 << 30) return (n / (1 << 30)).toFixed(1) + ' GiB'
  if (n >= 1 << 20) return (n / (1 << 20)).toFixed(1) + ' MiB'
  if (n >= 1 << 10) return (n / (1 << 10)).toFixed(1) + ' KiB'
  return n + ' B'
}
