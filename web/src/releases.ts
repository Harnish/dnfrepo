import type { ReleaseResult, Repo } from './api'

/** $variables in an upstream URL, as dnf writes them ($name or ${name}). */
export function urlVars(url: string): string[] {
  return [...new Set([...url.matchAll(/\$\{(\w+)\}|\$(\w+)/g)].map((m) => m[1] ?? m[2]))].sort()
}

export const isArchVar = (v: string) => v === 'basearch' || v === 'arch'

/** "44 x86_64" for a release of a meta repo. */
export const releaseName = (r: { release?: string; arch?: string }) => [r.release, r.arch].filter(Boolean).join(' ')

/** Distinct values the releases use, newest release first (44, 45, 46 -> 46, 45, 44). */
export function valuesOf(rels: Repo[], key: 'release' | 'arch'): string[] {
  return [...new Set(rels.map((r) => r[key]).filter((v): v is string => !!v))].sort((a, b) => b.localeCompare(a, undefined, { numeric: true }))
}

/** What an import or "add" did, for the status line. */
export function addSummary(r: { created?: ReleaseResult[]; failed?: ReleaseResult[] }): string {
  const made = (r.created ?? []).map(releaseName), bad = (r.failed ?? []).map((f) => `${releaseName(f)} not added: ${f.error}`)
  return [made.length ? `Added ${made.join(', ')}; first sync started` : '', ...bad].filter(Boolean).join('. ')
}
