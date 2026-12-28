import { FormEvent, useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api, fmtSize, Mirror, Repo, Usage } from '../api'
import { addSummary, isArchVar, releaseName, valuesOf } from '../releases'

const words = (s: string) => s.split(/[\s,]+/).filter(Boolean)

/** A meta repo's releases: sync, add and destroy them. */
export default function Releases({ meta, releases, onChanged }: { meta: Repo; releases: Repo[]; onChanged: () => Promise<void> }) {
  const vars = meta.meta_vars ?? []
  const byRelease = vars.includes('releasever'), byArch = vars.some(isArchVar)
  const [state, setState] = useState<Record<string, Mirror>>({})
  const [usage, setUsage] = useState<Usage>()
  const [ver, setVer] = useState('')
  const [arch, setArch] = useState('')
  const [group, setGroup] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [msg, setMsg] = useState('')

  const key = releases.map((r) => r.slug).join(' ')
  const refresh = useCallback(async () => {
    const all = await Promise.all(key.split(' ').filter(Boolean).map(async (s) => [s, await api.mirror(s)] as const))
    setState(Object.fromEntries(all))
    setUsage(await api.usage())
  }, [key])
  useEffect(() => { refresh().catch((x) => setErr(x.message)) }, [refresh])
  const running = Object.values(state).some((m) => m.state === 'running')
  useEffect(() => {
    if (!running) return
    const t = setInterval(() => refresh().catch(() => {}), 5000)
    return () => clearInterval(t)
  }, [running, refresh])

  const run = async (f: () => Promise<string>) => {
    setErr(''); setMsg(''); setBusy(true)
    try { setMsg(await f()) } catch (x) { setErr((x as Error).message) } finally { setBusy(false) }
  }
  const add = (ev: FormEvent) => {
    ev.preventDefault()
    run(async () => {
      const r = await api.addReleases(meta.slug, words(ver), words(arch))
      setVer(''); setArch('')
      await onChanged()
      return addSummary(r)
    })
  }
  const destroy = (which: { release?: string; arch?: string }) => {
    const hit = releases.filter((r) => (!which.release || r.release === which.release) && (!which.arch || r.arch === which.arch))
    const size = fmtSize(hit.reduce((n, r) => n + (usage?.repos[r.slug]?.bytes ?? 0), 0))
    if (!confirm(`Destroy ${hit.map(releaseName).join(', ')}? This deletes the packages and metadata (${size}). Machines using ${hit.length > 1 ? 'them' : 'it'} can no longer install from here.`)) return
    run(async () => {
      const r = await api.destroyReleases(meta.slug, which)
      setGroup('')
      await onChanged()
      return `Destroyed ${r.destroyed.join(', ')}`
    })
  }
  const groups = byRelease && byArch
    ? [...valuesOf(releases, 'release').map((v) => ({ id: `r:${v}`, label: `release ${v}`, which: { release: v } })), ...valuesOf(releases, 'arch').map((v) => ({ id: `a:${v}`, label: `architecture ${v}`, which: { arch: v } }))]
    : []
  const picked = groups.find((g) => g.id === group)
  const rows = [...releases].sort((a, b) => releaseName(b).localeCompare(releaseName(a), undefined, { numeric: true }))

  return (
    <>
      {err && <p className="error" role="alert">{err}</p>}
      {msg && <p className="ok">{msg}</p>}
      <table>
        <thead><tr>{byRelease && <th>Release</th>}{byArch && <th>Arch</th>}<th>Repo</th><th>Size</th><th>Status</th><th>Last run</th><th /></tr></thead>
        <tbody>
          {rows.map((r) => {
            const m = state[r.slug]
            return (
              <tr key={r.slug}>
                {byRelease && <td>{r.release}</td>}{byArch && <td>{r.arch}</td>}
                <td><Link to={`/repos/${r.slug}`}>{r.slug}</Link></td>
                <td className="nw">{usage?.repos[r.slug] ? fmtSize(usage.repos[r.slug].bytes) : ''}</td>
                <td>{m && (m.state === 'running' ? 'running…' : m.last_status || 'never run')}{m?.last_error && <span className="error"> {m.last_error}</span>}</td>
                <td className="nw small muted">{m?.last_run ? new Date(m.last_run).toLocaleString() : 'never'}</td>
                <td className="nw">
                  <button disabled={busy || m?.state === 'running'} onClick={() => run(async () => { await api.syncNow(r.slug); await refresh(); return `${releaseName(r)}: started` })}>{m?.mode === 'cache' ? 'Refresh index' : 'Sync now'}</button>{' '}
                  <button disabled={busy || m?.state === 'running'} onClick={() => destroy({ release: r.release, arch: r.arch })}>Destroy</button>
                </td>
              </tr>
            )
          })}
          {rows.length === 0 && <tr><td colSpan={7} className="muted">No releases. Add one below.</td></tr>}
        </tbody>
      </table>

      <form className="card" onSubmit={add}>
        <h2>Add {byRelease && byArch ? 'a release or architecture' : byRelease ? 'a release' : 'an architecture'}</h2>
        <div className="row">
          {byRelease && <label>Release<input value={ver} onChange={(e) => setVer(e.target.value)} placeholder={byArch && releases.length ? 'blank = all in use' : '46'} required={!byArch || !releases.length} /></label>}
          {byArch && <label>Architecture<input value={arch} onChange={(e) => setArch(e.target.value)} placeholder={byRelease && releases.length ? 'blank = all in use' : 'x86_64'} required={!byRelease || !releases.length} /></label>}
          <button className="primary" disabled={busy || !(ver + arch).trim()}>{busy ? 'Working…' : 'Add'}</button>
        </div>
        <p className="muted">Upstream is checked first; nothing is created for a release it does not have. The new repo uses this meta repo's settings and starts its first sync.</p>
      </form>

      {groups.length > 0 && (
        <div className="row">
          <label>Destroy a whole
            <select value={group} onChange={(e) => setGroup(e.target.value)}>
              <option value="">choose…</option>
              {groups.map((g) => <option key={g.id} value={g.id}>{g.label}</option>)}
            </select>
          </label>
          <button disabled={busy || !picked} onClick={() => picked && destroy(picked.which)}>Destroy</button>
        </div>
      )}
    </>
  )
}
