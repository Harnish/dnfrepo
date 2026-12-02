import type { ScanStatus } from './api'

/** Badge text for a scan status. */
export function scanLabel(s: ScanStatus): string {
  return { '': 'not scanned', pending: 'scanning…', pass: 'passed', fail: 'findings', error: 'scan error' }[s]
}

/** Rows still waiting on a scan, so the page knows to refresh. */
export function anyPending(rows: { scan: ScanStatus }[]): boolean {
  return rows.some((r) => r.scan === 'pending')
}
