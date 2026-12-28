import { FormEvent, useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api, ApiError, AptSource, Batch, Mirror, MirrorInput, MirrorMode, MirrorSchedule, RepoSection } from '../api'
import { dayName, describeSchedule } from '../schedule'
import { addSummary, isArchVar, urlVars } from '../releases'
import BatchTable from './BatchTable'

const browserTZ = () => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' } catch { return 'UTC' } }
const zones = (): string[] => { try { return (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf?.('timeZone') ?? [] } catch { return [] } }
const fmt = (t: string | null) => (t ? new Date(t).toLocaleString() : '')
const lines = (s: string) => s.split(/[\s,]+/).filter(Boolean)
const defaultSchedule = (): MirrorSchedule => ({ frequency: 'manual', time_of_day: '02:00', timezone: browserTZ(), weekdays: [], day_of_month: 1, paused: false })

/** Upstream, credentials, signature, filters and schedule form. `next` is the next stage's name, if any.
 *  metaVars: this is a meta repo, so the settings are its releases'. metaSlug: this is a release, so they are read-only. */
export default function MirrorPanel({ slug, deb = false, next, metaVars = [], metaSlug, onChanged }: { slug: string; deb?: boolean; next?: string; metaVars?: string[]; metaSlug?: string; onChanged: () => void }) {
  const [m, setM] = useState<Mirror | null>(null) // null = not configured yet
  const [batches, setBatches] = useState<Batch[]>([])
  const [ready, setReady] = useState(false)
  const [err, setErr] = useState('')
  const [msg, setMsg] = useState('')

  // form state
  const [src, setSrc] = useState<'url' | 'file'>('url')
  const [url, setUrl] = useState('')
  const [repoFile, setRepoFile] = useState('')
  const [sections, setSections] = useState<RepoSection[]>([])
  const [sectionIDs, setSectionIDs] = useState<string[]>([]) // from a 400 when sections were not parsed here
  const [section, setSection] = useState('')
  const [apt, setApt] = useState<AptSource[]>([]) // what an imported .sources file or PPA offers
  const [aptPick, setAptPick] = useState(0)
  const [vars, setVars] = useState<Record<string, string>>({})
  const [varNames, setVarNames] = useState<string[]>([])
  const [user, setUser] = useState('')
  const [token, setToken] = useState('')
  const [clearCreds, setClearCreds] = useState(false)
  const [gpg, setGpg] = useState('')
  const [reqSig, setReqSig] = useState(false)
  const [arches, setArches] = useState('')
  const [suite, setSuite] = useState('')
  const [components, setComponents] = useState('main')
  const [include, setInclude] = useState('')
  const [exclude, setExclude] = useState('')
  const [keepLatest, setKeepLatest] = useState(0)
  const [sched, setSched] = useState<MirrorSchedule>(defaultSchedule())
  const [mode, setMode] = useState<MirrorMode>('sync')
  const cache = mode === 'cache'
  const isMeta = metaVars.length > 0

  const status = useCallback(async () => {
    try { setM(await api.mirror(slug)) } catch (x) { if (!(x instanceof ApiError && x.status === 404)) throw x }
    setBatches(await api.batches(slug))
  }, [slug])

  const fill = (c: Mirror) => {
    setUrl(c.upstream_url); setUser(c.username); setGpg(c.gpg_key); setReqSig(c.require_signature)
    setSuite(c.suite ?? ''); setComponents((c.components ?? ['main']).join(' '))
    setArches(c.arches.join(' ')); setInclude(c.include.join(' ')); setExclude(c.exclude.join(' '))
    setKeepLatest(c.keep_latest); setMode(c.mode ?? 'sync'); setSched({ ...defaultSchedule(), ...c.schedule, weekdays: c.schedule.weekdays ?? [] })
  }

  useEffect(() => {
    let live = true
    api.mirror(slug).then((c) => { if (live) { setM(c); fill(c) } }, (x) => { if (!(x instanceof ApiError && x.status === 404)) setErr(x.message) })
      .then(() => api.batches(slug)).then((b) => live && setBatches(b)).catch(() => {}).finally(() => live && setReady(true))
    return () => { live = false }
  }, [slug])

  // Poll only while a sync is running; the interval is cleared on unmount or when it stops.
  const running = m?.state === 'running'
  useEffect(() => {
    if (!running) return
    // light poll: only the mirror status; batches and the page reload once when the sync finishes
    const t = setInterval(() => {
      api.mirror(slug).then((c) => { setM(c); if (c.state !== 'running') { api.batches(slug).then(setBatches); onChanged() } }).catch(() => {})
    }, 5000)
    return () => clearInterval(t)
  }, [running, slug, onChanged])

  // variables to prompt for: those of the parsed section plus any the server reported missing
  const shownVars = deb || isMeta ? [] : [...new Set([...(src === 'url' ? urlVars(url) : sections.find((s) => s.id === section)?.variables ?? []), ...varNames])]
  const varyArch = [...metaVars, ...shownVars].some(isArchVar) // each arch has its own URL, so there is nothing to filter

  async function parse() {
    setErr('')
    try {
      const r = await api.parseRepo(repoFile)
      setSections(r.sections); setSection(r.sections[0]?.id ?? '')
      setVarNames([])
    } catch (x) { setErr((x as Error).message) }
  }

  // deb: an import only fills in the form, so everything can be checked before saving
  function pickApt(all: AptSource[], i: number) {
    const s = all[i]
    setApt(all); setAptPick(i); setUrl(s.upstream_url); setSuite(s.suite); setComponents(s.components.join(' '))
    setArches((was) => s.arches.join(' ') || was || 'amd64'); setGpg(s.gpg_key); setReqSig(s.gpg_key !== '')
  }
  async function importApt() {
    setErr(''); setMsg('')
    try { pickApt((await api.parseApt(repoFile)).sources, 0); setMsg('Form filled in. Check it, then save.') } catch (x) { setApt([]); setErr((x as Error).message) }
  }

  async function save(ev: FormEvent) {
    ev.preventDefault()
    setErr(''); setMsg('')
    if (sched.frequency === 'weekly' && sched.weekdays.length === 0) { setErr('Pick at least one weekday for a weekly schedule'); return }
    const body: MirrorInput = {
      gpg_key: gpg, require_signature: reqSig, arches: varyArch ? [] : lines(arches), include: lines(include), exclude: lines(exclude),
      keep_latest: keepLatest, schedule: sched, mode,
    }
    if (deb) { body.suite = suite; body.components = lines(components) }
    if (src === 'url' || deb) body.upstream_url = url
    else {
      body.repo_file = repoFile
      if (section) body.section = section
    }
    if (!deb) {
      const used = shownVars.filter((n) => vars[n] !== undefined && vars[n] !== '')
      if (used.length) body.vars = Object.fromEntries(used.map((n) => [n, vars[n]]))
    }
    if (user !== (m?.username ?? '')) body.username = user // "" clears it; unchanged keeps
    if (token) body.token = token // write-only: blank keeps the stored one
    if (clearCreds) body.clear_credentials = true
    try {
      const c = await api.putMirror(slug, body)
      setM(c); setToken(''); setClearCreds(false); setSectionIDs([]); setVarNames([]); setSections([])
      fill(c); setSrc('url'); setMsg(['Mirror saved', addSummary(c)].filter(Boolean).join('. ')); onChanged(); await status()
    } catch (x) {
      if (x instanceof ApiError && x.status === 400) {
        const mv = x.data.missing_vars as string[] | undefined
        const ids = x.data.sections as string[] | undefined
        if (mv?.length) setVarNames((v) => [...new Set([...v, ...mv])])
        if (ids?.length) { setSectionIDs(ids); setSection((s) => s || ids[0]) }
      }
      setErr((x as Error).message)
    }
  }

  async function sync() {
    setErr(''); setMsg('')
    try { await api.syncNow(slug); setMsg(cache ? 'Index refresh started' : 'Sync started') } catch (x) {
      if (x instanceof ApiError && x.status === 409) setMsg(cache ? 'A refresh is already running' : 'A sync is already running')
      else setErr((x as Error).message)
    }
    await status().catch(() => {})
  }

  async function promote(b: Batch) {
    if (!next || !confirm(`Promote every package from batch ${b.id} to ${next}?`)) return
    setErr(''); setMsg('')
    try {
      const r = await api.promoteBatch(slug, b.id)
      setMsg(`Promoted ${r.promoted.length} to ${r.to}` + (r.skipped.length ? `, ${r.skipped.length} already there` : ''))
      onChanged()
    } catch (x) { setErr((x as Error).message) }
  }

  async function remove() {
    if (!confirm('Stop mirroring? The repo becomes a normal first stage and keeps its packages.')) return
    setErr('')
    try { await api.deleteMirror(slug); setM(null); onChanged() } catch (x) { setErr((x as Error).message) }
  }

  if (!ready) return <p className="muted">Loading mirror…</p>
  const sectionOpts = sections.length ? sections.map((s) => ({ id: s.id, name: s.name })) : sectionIDs.map((id) => ({ id, name: id }))
  const setS = (p: Partial<MirrorSchedule>) => setSched({ ...sched, ...p })

  return (
    <>
      <h2>Mirror</h2>
      {err && <p className="error" role="alert">{err}</p>}
      {msg && <p className="ok">{msg}</p>}
      {metaSlug && <p className="muted">The upstream, credentials, filters and schedule are set on <Link to={`/repos/${metaSlug}?tab=mirror`}>{metaSlug}</Link> and apply to all its releases.</p>}
      {isMeta && <p className="muted">These settings apply to every release. Add or destroy releases on the Releases tab.</p>}
      {m && !isMeta && (
        <div className="card">
          <p>
            Status: <strong>{m.state === 'running' ? (cache ? 'refreshing index…' : 'syncing…') : m.last_status || (cache ? 'index never refreshed' : 'never synced')}</strong>
            {m.last_error && <span className="error"> {m.last_error}</span>}
          </p>
          <p className="muted">Last run: {fmt(m.last_run) || 'never'} · Next run: {fmt(m.next_run) || 'none'} · {describeSchedule(m.schedule)}</p>
          <div className="row">
            <button className="primary" onClick={sync} disabled={running}>{cache ? 'Refresh index' : 'Sync now'}</button>
            {!metaSlug && <button onClick={remove} disabled={running}>Stop mirroring</button>}
          </div>
        </div>
      )}

      {!metaSlug && <form className="card" onSubmit={save}>
        <fieldset>
          <legend>Mode</legend>
          <label className="inline"><input type="radio" name="mode" checked={!cache} onChange={() => setMode('sync')} /> Sync: download every wanted package on schedule</label>
          <label className="inline"><input type="radio" name="mode" checked={cache} onChange={() => setMode('cache')} /> Cache: download a package the first time a host requests it</label>
          {cache && <p className="muted">The schedule refreshes upstream's index only. Hosts see every upstream package; include/exclude filters do not apply{deb ? ' (arches still pick which indexes are published)' : ''}. Keep latest keeps the most recently pulled versions per package. Mode can only change while the repo has no packages.</p>}
        </fieldset>
        <fieldset>
          <legend>Upstream</legend>
          {!deb && <div className="row">
            <label className="inline"><input type="radio" name="src" checked={src === 'url'} onChange={() => setSrc('url')} /> Repo URL</label>
            <label className="inline"><input type="radio" name="src" checked={src === 'file'} onChange={() => setSrc('file')} /> .repo file</label>
          </div>}
          {deb && <>
            <label>Import from a .sources file, its URL, or a PPA (optional)
              <textarea rows={3} value={repoFile} onChange={(e) => setRepoFile(e.target.value)} placeholder="ppa:user/ppa-name" />
            </label>
            <button type="button" onClick={importApt} disabled={!repoFile.trim()}>Fill in the form</button>
            {apt.length > 1 && (
              <label>Suite to mirror
                <select value={aptPick} onChange={(e) => pickApt(apt, Number(e.target.value))}>
                  {apt.map((s, i) => <option key={i} value={i}>{s.suite} ({s.upstream_url})</option>)}
                </select>
              </label>
            )}
            {apt[aptPick]?.key_file && <p className="muted">The file points to a key on the client (<code>{apt[aptPick].key_file}</code>). To verify signatures, paste that key under Signature.</p>}
          </>}
          {src === 'url' || deb ? (
            <label>Upstream URL<input value={url} onChange={(e) => setUrl(e.target.value)} placeholder={deb ? 'https://deb.debian.org/debian/' : 'https://pkgs.example.org/el9/x86_64/'} required /></label>
          ) : (
            <>
              <label>.repo file: paste its text or its URL<textarea rows={6} value={repoFile} onChange={(e) => setRepoFile(e.target.value)} placeholder="https://download.docker.com/linux/fedora/docker-ce.repo" required /></label>
              <button type="button" onClick={parse} disabled={!repoFile.trim()}>Read .repo file</button>
            </>
          )}
          {deb && (
            <div className="row">
              <label>Suite<input value={suite} onChange={(e) => setSuite(e.target.value)} placeholder="bookworm" required /></label>
              <label>Components<input value={components} onChange={(e) => setComponents(e.target.value)} placeholder="main contrib" required /></label>
            </div>
          )}
          {src === 'file' && !deb && sectionOpts.length > 1 && (
            <label>Section
              <select value={section} onChange={(e) => setSection(e.target.value)}>
                {sectionOpts.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
              </select>
            </label>
          )}
          {shownVars.map((n) => (
            <label key={n}>{n === 'releasever' ? 'Releases to mirror, for ' : isArchVar(n) ? 'Architectures to mirror, for ' : 'Value for '}<code>${n}</code>
              <input value={vars[n] ?? ''} onChange={(e) => setVars({ ...vars, [n]: e.target.value })} placeholder={n === 'releasever' ? '44 45' : isArchVar(n) ? 'x86_64 aarch64' : ''} required />
            </label>
          ))}
          {shownVars.some((n) => n === 'releasever' || isArchVar(n)) && <p className="muted">Saving makes this a meta repo: one <code>.repo</code> file for your machines, and a repo here for each value. You can add or destroy releases later.</p>}
        </fieldset>

        <fieldset>
          <legend>Credentials {m?.has_credentials && <span className="badge">stored</span>}</legend>
          <div className="row">
            <label>Username<input value={user} onChange={(e) => setUser(e.target.value)} autoComplete="off" /></label>
            <label>Token<input type="password" value={token} onChange={(e) => setToken(e.target.value)} autoComplete="new-password"
              placeholder={m?.has_credentials ? 'leave blank to keep the stored token' : ''} /></label>
          </div>
          {m?.has_credentials && <label className="inline"><input type="checkbox" checked={clearCreds} onChange={(e) => setClearCreds(e.target.checked)} /> Clear credentials</label>}
        </fieldset>

        <fieldset>
          <legend>Signature</legend>
          <label>GPG public key (armored)<textarea rows={4} value={gpg} onChange={(e) => setGpg(e.target.value)} /></label>
          {m?.gpg_key_url && !gpg && <p className="muted">Fetched for each release from <code>{m.gpg_key_url}</code></p>}
          <label className="inline"><input type="checkbox" checked={reqSig} onChange={(e) => setReqSig(e.target.checked)} /> Require a valid signature</label>
        </fieldset>

        <fieldset>
          <legend>{cache ? 'Retention' : 'Filters'}</legend>
          <div className="row">
            {(deb || !cache) && !varyArch && <label>Arches<input value={arches} onChange={(e) => setArches(e.target.value)} placeholder={deb ? 'amd64 arm64' : 'x86_64 noarch'} required={deb} /></label>}
            {!cache && <>
            <label>Include (name globs)<input value={include} onChange={(e) => setInclude(e.target.value)} /></label>
            <label>Exclude (name globs)<input value={exclude} onChange={(e) => setExclude(e.target.value)} /></label>
            </>}
            <label>Keep latest (0 = all)<input type="number" min={0} value={keepLatest} onChange={(e) => setKeepLatest(Math.max(0, Number(e.target.value) || 0))} /></label>
          </div>
        </fieldset>

        <fieldset>
          <legend>Schedule</legend>
          <div className="row">
            <label>Frequency
              <select value={sched.frequency} onChange={(e) => setS({ frequency: e.target.value as MirrorSchedule['frequency'] })}>
                <option value="manual">Manual only</option><option value="daily">Daily</option><option value="weekly">Weekly</option><option value="monthly">Monthly</option>
              </select>
            </label>
            {sched.frequency !== 'manual' && <>
              <label>Time<input type="time" value={sched.time_of_day} onChange={(e) => setS({ time_of_day: e.target.value })} required /></label>
              <label>Time zone<input list="tz-list" value={sched.timezone} onChange={(e) => setS({ timezone: e.target.value })} required /></label>
              <datalist id="tz-list">{zones().map((z) => <option key={z} value={z} />)}</datalist>
            </>}
            {sched.frequency === 'monthly' && <label>Day of month<input type="number" min={1} max={31} value={sched.day_of_month} onChange={(e) => setS({ day_of_month: Number(e.target.value) || 1 })} /></label>}
          </div>
          {sched.frequency === 'weekly' && (
            <div className="row">
              {[0, 1, 2, 3, 4, 5, 6].map((d) => (
                <label key={d} className="inline"><input type="checkbox" checked={sched.weekdays.includes(d)}
                  onChange={() => setS({ weekdays: sched.weekdays.includes(d) ? sched.weekdays.filter((x) => x !== d) : [...sched.weekdays, d] })} /> {dayName(d)}</label>
              ))}
            </div>
          )}
          <label className="inline"><input type="checkbox" checked={sched.paused} onChange={(e) => setS({ paused: e.target.checked })} /> Pause scheduled {cache ? 'refreshes' : 'syncs'}</label>
        </fieldset>

        <button className="primary">Save mirror</button>
      </form>}

      {!isMeta && <BatchTable batches={batches} next={next} onPromote={promote} />}
    </>
  )
}
