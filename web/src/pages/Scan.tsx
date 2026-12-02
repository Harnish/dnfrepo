import { useEffect, useState } from 'react'
import { api, ScanResult, ScanStatus } from '../api'
import { scanLabel } from '../scan'

/** A scan status badge; clicking it opens the result. */
export function ScanBadge({ status, onOpen }: { status: ScanStatus; onOpen: () => void }) {
  return <button type="button" className={`badge scan-${status || 'none'}`} onClick={onOpen} disabled={!status}>{scanLabel(status)}</button>
}

/** The scanner output for one digest, with a rescan action. */
export function ScanPanel({ title, digest, onRescan, onClose }: { title: string; digest: string; onRescan: () => Promise<unknown>; onClose: () => void }) {
  const [r, setR] = useState<ScanResult | null>(null)
  const [err, setErr] = useState('')
  useEffect(() => { setR(null); api.scanResult(digest).then(setR).catch((x) => setErr(x.message)) }, [digest])
  return (
    <div className="card">
      <div className="row">
        <h2 style={{ margin: 0 }}>Scan: {title}</h2>
        <span className="spacer" />
        <button onClick={() => onRescan().then(onClose).catch((x) => setErr(x.message))}>Rescan</button>
        <button onClick={onClose}>Close</button>
      </div>
      {err && <p className="error">{err}</p>}
      {r && <>
        <p><span className={`badge scan-${r.status}`}>{scanLabel(r.status)}</span> <span className="muted small">{r.scanned_at ? new Date(r.scanned_at).toLocaleString() : 'queued'} · <code>{r.digest.slice(7, 19)}</code></span></p>
        {r.output ? <pre className="scan-out">{r.output}</pre> : <p className="muted">No output.</p>}
      </>}
    </div>
  )
}
