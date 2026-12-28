/** Collapsed list of revoked credentials, kept out of the main table. Their names stay taken. */
export default function Archived({ rows }: { rows: { id: number; name: string }[] }) {
  if (rows.length === 0) return null
  return (
    <details>
      <summary className="muted">Archived ({rows.length})</summary>
      <p className="muted">Revoked, no longer work. Their names cannot be used again.</p>
      <ul>{rows.map((r) => <li key={r.id}>{r.name}</li>)}</ul>
    </details>
  )
}
