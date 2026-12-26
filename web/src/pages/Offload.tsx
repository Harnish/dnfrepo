import { useEffect, useState } from 'react'
import { api, fmtSize, type OffloadStatus } from '../api'

/** Checkbox for serving a repo's or image's downloads from the S3 bucket. Hidden when the
 *  server has no bucket configured. */
export default function OffloadToggle({ on, what, onChange }: { on: boolean; what: string; onChange: (on: boolean) => void }) {
  const [st, setSt] = useState<OffloadStatus | null>(null)
  useEffect(() => { api.offload().then(setSt).catch(() => {}) }, [on])
  if (!st?.enabled) return null
  return (
    <div>
      <label className="inline"><input type="checkbox" checked={on} onChange={(e) => onChange(e.target.checked)} /> Offload downloads: send clients to the S3 bucket for {what}</label>
      <p className="muted small">
        Copies are stored with your bucket provider. Anyone who gets a download link can use it for up to 15 minutes. Turning this off deletes the copies after a day.
        {' '}Whole server: {st.ready.count} uploaded ({fmtSize(st.ready.bytes)}), {st.pending.count} waiting ({fmtSize(st.pending.bytes)}){st.failed.count > 0 && <>, {st.failed.count} failed</>}.
      </p>
      {!st.healthy && <p className="error">Bucket not reachable, so downloads are served from this server.</p>}
      {st.error && <p className="error">{st.error}</p>}
    </div>
  )
}
