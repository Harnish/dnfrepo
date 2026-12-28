import { FormEvent, useCallback, useEffect, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { byLastPulled, nextMirrorFor } from '../mirrorState'
import MirrorPanel from './MirrorPanel'
import BatchTable from './BatchTable'
import Releases from './Releases'
import { FilterBox, Pager, SortTh, usePaged, useTable } from './Pager'
import { api, ApiError, AuditEvent, Batch, fmtSize, Mode, Pkg, Repo, RepoUser, Source, sourcesListLine } from '../api'
import { anyPending } from '../scan'
import OffloadToggle from './Offload'
import { ScanBadge, ScanPanel } from './Scan'

export default function RepoDetail() {
  const { slug = '' } = useParams()
  const nav = useNavigate()
  const [params, setParams] = useSearchParams()
  const [repos, setRepos] = useState<Repo[]>([])
  const [pkgs, setPkgs] = useState<Pkg[]>([])
  const [batches, setBatches] = useState<Batch[]>([])
  const [sources, setSources] = useState<Source[]>([])
  const [audit, setAudit] = useState<AuditEvent[]>([])
  const [users, setUsers] = useState<RepoUser[]>([])
  const [granted, setGranted] = useState<number[]>([])
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [ips, setIps] = useState('')
  const [mode, setMode] = useState<Mode>('public')
  const [err, setErr] = useState('')
  const [msg, setMsg] = useState('')
  const [src, setSrc] = useState({ kind: 'github', spec: '' })
  const [mirrorFor, setMirrorFor] = useState<string | null>(null)
  const [cacheFor, setCacheFor] = useState<string | null>(null) // slug whose mirror is in cache mode
  const [keep, setKeep] = useState(0)
  const [rules, setRules] = useState<{ name: string; keep: number }[]>([])
  const [scanCfg, setScanCfg] = useState<{ packages: boolean; images: boolean } | null>(null)
  const [scanOpen, setScanOpen] = useState<Pkg | null>(null)
  const [scanPolicy, setScanPolicy] = useState({ ingest: false, promotion: false })

  const mirrorParam = params.get('mirror') === '1'
  const repo = repos.find((r) => r.slug === slug)
  const next = repos.find((r) => r.previous === slug)
  const deb = repo?.kind === 'deb'
  const first = repo ? !repo.previous : false
  const isMirror = mirrorFor === slug && first
  const isMeta = !!repo?.meta_vars?.length // holds no packages itself, its releases do
  const isRelease = !!repo?.meta // access and settings come from its meta repo
  const releases = repos.filter((r) => r.meta === slug)
  const cache = isMirror && cacheFor === slug
  const scanOn = !!scanCfg?.packages
  const cols = (deb ? 9 : 8) + (cache ? 1 : 0) + (scanOn ? 1 : 0)
  const source = params.get('source') // set by clicking a source's Spec: only its packages
  const listed = source ? pkgs.filter((p) => p.source === source) : pkgs
  const shown = cache ? byLastPulled(listed) : listed
  const pkgT = useTable(shown, (p, k) => k === 'version' ? (deb ? p.version : `${p.version}-${p.release}`) : p[k as keyof Pkg] as string | number,
    (p) => [p.name, p.version, p.release, p.arch, p.component, p.filename])
  const pkgPg = pkgT.pg
  const srcT = useTable(sources, (s, k) => s[k as keyof Source] as string | number | null,
    (s) => [s.kind, s.spec, s.last_status, s.last_error])
  const srcPg = srcT.pg
  const auditPg = usePaged(audit)

  const showBatches = !isMirror && batches.length > 0
  const tabs: [string, string][] = [
    isMeta ? ['releases', `Releases (${releases.length})`] : ['packages', `Packages (${pkgs.length})`],
    ...(first && !isMirror ? [['sources', `Sources (${sources.length})`] as [string, string]] : []),
    ...(isMirror ? [['mirror', 'Mirror'] as [string, string]] : []),
    ...(showBatches ? [['batches', `Batches (${batches.length})`] as [string, string]] : []),
    ...(isRelease ? [] : [['access', 'Access'], ['retention', 'Retention'], ['scanning', 'Scanning']] as [string, string][]), ['activity', 'Activity'], ['pipeline', 'Pipeline'],
  ]
  const tab = tabs.some(([k]) => k === params.get('tab')) ? params.get('tab')! : tabs[0][0]
  const setTab = (k: string) => setParams((p) => { const n = new URLSearchParams(p); n.set('tab', k); n.delete('source'); return n }, { replace: true })

  const run = async (f: () => Promise<unknown>, ok = '') => {
    setErr(''); setMsg('')
    try { await f(); if (ok) setMsg(ok) } catch (x) { setErr((x as Error).message) }
  }

  const load = useCallback(async () => {
    const rs = await api.repos()
    setRepos(rs)
    const r = rs.find((x) => x.slug === slug)
    if (!r) return
    setMode(r.mode)
    setIps(r.ips.join('\n'))
    setKeep(r.keep)
    setScanPolicy({ ingest: r.scan_block_ingest, promotion: r.scan_block_promotion })
    setRules(Object.entries(r.keep_overrides ?? {}).map(([name, k]) => ({ name, keep: k })))
    const [p, a, b] = await Promise.all([api.packages(slug), api.audit(slug), api.batches(slug)])
    setPkgs(p); setAudit(a); setBatches(b); setSelected(new Set())
    if (r.previous) setMirrorFor(null)
    if (!r.previous) {
      setSources(await api.sources(slug))
      // 404 = not a mirror; a freshly created "mirror" repo (?mirror=1) shows the empty form
      const mc = await api.mirror(slug).then((c) => c, (x) => { if (x instanceof ApiError && x.status === 404) return null; throw x })
      setCacheFor(mc?.mode === 'cache' ? slug : null)
      setMirrorFor((was) => nextMirrorFor(was, slug, true, mc !== null, mirrorParam))
    }
    if (r.mode === 'users') {
      setUsers(await api.repoUsers())
      setGranted((await api.repoGrants(slug)).user_ids)
    }
  }, [slug, mirrorParam])
  useEffect(() => { load().catch((x) => setErr(x.message)) }, [load])
  useEffect(() => { api.scanConfig().then(setScanCfg).catch(() => {}) }, [])
  useEffect(() => { // pick up background scan results
    if (!anyPending(pkgs)) return
    const t = setTimeout(() => api.packages(slug).then(setPkgs).catch(() => {}), 5000)
    return () => clearTimeout(t)
  }, [pkgs, slug])

  if (!repo) return <p className="muted">{err || 'Loading…'}</p>

  const toggle = (f: string) => setSelected((s) => { const n = new Set(s); n.has(f) ? n.delete(f) : n.add(f); return n })

  async function saveAccess(ev: FormEvent) {
    ev.preventDefault()
    run(async () => {
      await api.updateRepo(slug, { mode })
      if (mode === 'ips') await api.setIPs(slug, ips.split(/[\s,]+/).filter(Boolean))
      if (mode === 'users') await api.setRepoGrants(slug, granted)
      await load()
    }, 'Access saved')
  }

  return (
    <>
      <h1>{repo.name} <span className={`badge ${repo.mode}`}>{repo.mode}</span></h1>
      <p>
        <a href={`/r/${slug}/`}>Browse</a> · {!deb && <><a href={`/r/${slug}/${slug}.repo`}>{slug}.repo</a></>}{!isMeta && <>{!deb && ' · '}<a href={`/r/${slug}/feed.xml`}>RSS</a></>}
        {isRelease && <> · release of <Link to={`/repos/${repo.meta}`}>{repo.meta}</Link>, which sets its access, retention and mirror settings</>}
        {repo.previous && <> · promoted from <Link to={`/repos/${repo.previous}`}>{repo.previous}</Link></>}
        {next && <> · promotes to <Link to={`/repos/${next.slug}`}>{next.name}</Link></>}
      </p>
      {deb ? (
        <div className="muted">
          Install:
          <pre>{`curl -fsS ${location.origin}/gpg.key | sudo tee /etc/apt/keyrings/dnfrepo.asc\necho "${sourcesListLine(repo, location.origin)}" | sudo tee /etc/apt/sources.list.d/${slug}.list\nsudo apt update`}</pre>
        </div>
      ) : (
        <p className="muted">Install: <code>sudo dnf config-manager addrepo --from-repofile={location.origin}/r/{slug}/{slug}.repo</code></p>
      )}
      {err && <p className="error">{err}</p>}
      {msg && <p className="ok">{msg}</p>}

      <nav className="tabs" role="tablist">
        {tabs.map(([k, label]) => (
          <button key={k} type="button" role="tab" aria-selected={tab === k} className={tab === k ? 'active' : ''} onClick={() => setTab(k)}>{label}</button>
        ))}
      </nav>

      {tab === 'releases' && <Releases meta={repo} releases={releases} onChanged={load} />}
      {tab === 'packages' && <>
      {source && <p>From <strong>{source}</strong>: {listed.length} package{listed.length === 1 ? '' : 's'}, {fmtSize(listed.reduce((n, p) => n + p.size, 0))} · <button type="button" onClick={() => setTab('packages')}>Show all packages</button></p>}
      {listed.length > 0 && <FilterBox {...pkgT.filter} />}
      <table>
        <thead><tr><th /><SortTh k="name" label="Name" t={pkgT} /><SortTh k="version" label="Version" t={pkgT} /><SortTh k="arch" label="Arch" t={pkgT} />{deb && <SortTh k="component" label="Component" t={pkgT} />}<SortTh k="size" label="Size" t={pkgT} /><SortTh k="added_at" label="Added" t={pkgT} />{cache && <SortTh k="last_pulled" label="Last pulled" t={pkgT} />}{scanOn && <SortTh k="scan" label="Scan" t={pkgT} />}<SortTh k="filename" label="File" t={pkgT} /><th /></tr></thead>
        <tbody>
          {pkgPg.items.map((p) => (
            <tr key={p.filename}>
              <td><input type="checkbox" checked={selected.has(p.filename)} onChange={() => toggle(p.filename)} aria-label={`select ${p.filename}`} /></td>
              <td>{p.name}</td><td className="nw">{deb ? p.version : `${p.version}-${p.release}`}</td><td className="nw">{p.arch}</td>{deb && <td className="nw">{p.component}</td>}<td className="nw">{fmtSize(p.size)}</td><td className="nw small muted" title={new Date(p.added_at).toLocaleString()}>{new Date(p.added_at).toLocaleDateString()}</td>{cache && <td className="nw">{new Date(p.last_pulled).toLocaleString()}</td>}{scanOn && <td className="nw"><ScanBadge status={p.scan} onOpen={() => setScanOpen(p)} /></td>}
              <td><a href={deb ? `/r/${slug}/pool/${p.component}/${p.filename}` : `/r/${slug}/${p.filename}`}>{p.filename}</a></td>
              <td><button onClick={() => confirm(`Delete ${p.filename}?`) && run(async () => { await api.deletePackage(slug, p.filename); await load() })}>Delete</button></td>
            </tr>
          ))}
          {listed.length > 0 && pkgPg.total === 0 && <tr><td colSpan={cols} className="muted">No matches.</td></tr>}
          {listed.length === 0 && <tr><td colSpan={cols} className="muted">{source ? 'No packages here from this source.' : cache ? 'Nothing cached yet: packages are stored when a host first downloads them.' : 'No packages.'}</td></tr>}
        </tbody>
      </table>
      <Pager {...pkgPg} />
      {scanOpen && <ScanPanel title={scanOpen.filename} digest={`sha256:${scanOpen.sha256}`} onClose={() => setScanOpen(null)}
        onRescan={async () => { await api.rescanRepo(slug, scanOpen.filename); await load() }} />}
      <div className="row">
        {next && (
          <button className="primary" disabled={selected.size === 0}
            onClick={() => run(async () => {
              const r = await api.promote(slug, [...selected])
              setMsg(`Promoted ${r.promoted.length} to ${r.to}` + (r.skipped.length ? `, ${r.skipped.length} already there` : ''))
              await load()
            })}>
            Promote {selected.size || ''} selected → {next.name}
          </button>
        )}
        {first && !isMirror && (
          <label className="upload">{deb ? 'Upload deb' : 'Upload rpm'}
            <input type="file" accept={deb ? '.deb' : '.rpm'} onChange={(e) => { const f = e.target.files?.[0]; if (f) run(async () => { await api.upload(slug, f); await load() }, `Uploaded ${f.name}`); e.target.value = '' }} />
          </label>
        )}
        {first && isMirror && <span className="muted">{cache ? 'Packages are cached on first download.' : 'Packages arrive by sync.'}</span>}
        {!first && <span className="muted">Packages arrive here only by promotion.</span>}
        {scanOn && !source && pkgs.length > 0 && <button onClick={() => run(async () => { const r = await api.rescanRepo(slug); await load(); setMsg(`Queued ${r.queued} package(s) for scanning`) })}>Rescan all</button>}
      </div>
      </>}

      {tab === 'access' && <OffloadToggle on={repo.offload} what="this repo's packages" onChange={(offload) => run(async () => { await api.updateRepo(slug, { offload }); await load() }, 'Offload setting saved')} />}
      {tab === 'access' && <form className="card" onSubmit={saveAccess}>
        <label>Who can pull
          <select value={mode} onChange={(e) => setMode(e.target.value as Mode)}>
            <option value="public">anyone (public)</option><option value="ips">only these IPs</option><option value="users">only these users</option>
          </select>
        </label>
        {mode === 'ips' && <label>IPs / CIDR ranges (one per line)<textarea rows={4} value={ips} onChange={(e) => setIps(e.target.value)} placeholder="10.0.0.0/8&#10;203.0.113.7" /></label>}
        {mode === 'users' && (
          <fieldset>
            <legend>Allowed users</legend>
            {users.filter((u) => !u.revoked).map((u) => (
              <label key={u.id} className="inline"><input type="checkbox" checked={granted.includes(u.id)}
                onChange={() => setGranted((g) => g.includes(u.id) ? g.filter((x) => x !== u.id) : [...g, u.id])} /> {u.name}</label>
            ))}
            {users.length === 0 && <span className="muted">No repo users yet — create some on the Repo users page.</span>}
          </fieldset>
        )}
        <button className="primary">Save access</button>
      </form>}

      {tab === 'retention' && <form className="card" onSubmit={(ev) => {
        ev.preventDefault()
        run(async () => {
          const overrides = Object.fromEntries(rules.filter((r) => r.name.trim()).map((r) => [r.name.trim(), r.keep]))
          const res = await api.setKeep(slug, keep, overrides)
          await load()
          setMsg(res.purged.length ? `Saved. Purged ${res.purged.length} old version(s): ${res.purged.join(', ')}` : 'Saved. Nothing to purge.')
        })
      }}>
        <p className="muted">Keep only the newest N versions of each package in this repo; older ones are deleted. 0 keeps everything. Applies now and after every upload or promotion here.</p>
        <label>Default versions to keep
          <input type="number" min={0} value={keep} onChange={(e) => setKeep(Math.max(0, Number(e.target.value) || 0))} />
        </label>
        {rules.map((r, i) => (
          <div className="row" key={i}>
            <label>Package name
              <input value={r.name} onChange={(e) => setRules(rules.map((x, j) => j === i ? { ...x, name: e.target.value } : x))} placeholder="plexmediaserver" />
            </label>
            <label>Keep
              <input type="number" min={0} value={r.keep} onChange={(e) => setRules(rules.map((x, j) => j === i ? { ...x, keep: Math.max(0, Number(e.target.value) || 0) } : x))} />
            </label>
            <button type="button" onClick={() => setRules(rules.filter((_, j) => j !== i))}>Remove</button>
          </div>
        ))}
        <div className="row">
          <button type="button" onClick={() => setRules([...rules, { name: '', keep: 1 }])}>Add per-package limit</button>
          <button className="primary">Save &amp; apply</button>
        </div>
      </form>}

      {tab === 'scanning' && <form className="card" onSubmit={(ev) => {
        ev.preventDefault()
        run(async () => { await api.updateRepo(slug, { scan_block_ingest: scanPolicy.ingest, scan_block_promotion: scanPolicy.promotion }); await load() }, 'Scanning settings saved')
      }}>
        {!scanOn && <p className="notice card">Package scanning is off. Set <code>SCAN_COMMAND</code> on the server (for example <code>jf scan {'{file}'}</code> for JFrog Xray) to enable it; these settings take effect once it is on.</p>}
        <p className="muted">Every new package is scanned in the background; results show in the Scan column. These settings decide whether a result can stop a package.</p>
        {first && <label className="inline"><input type="checkbox" checked={scanPolicy.ingest} onChange={(e) => setScanPolicy({ ...scanPolicy, ingest: e.target.checked })} />
          Block ingest: scan uploads{isMirror ? ' and synced packages' : ' and source downloads'} before they enter this repo, and refuse ones that don't pass</label>}
        {!first && <label className="inline"><input type="checkbox" checked={scanPolicy.promotion} onChange={(e) => setScanPolicy({ ...scanPolicy, promotion: e.target.checked })} />
          Block promotion: accept packages promoted from {repo.previous} only once their scan passed</label>}
        <button className="primary">Save</button>
      </form>}

      {tab === 'sources' && (
        <>
          {sources.length > 0 && <FilterBox {...srcT.filter} />}
          <table>
            <thead><tr><SortTh k="kind" label="Kind" t={srcT} /><SortTh k="spec" label="Spec" t={srcT} /><SortTh k="last_run" label="Last run" t={srcT} /><SortTh k="last_status" label="Status" t={srcT} /><th /></tr></thead>
            <tbody>
              {srcPg.items.map((s) => (
                <tr key={s.id}>
                  <td>{s.kind === 'github' ? <a href={`https://github.com/${s.spec}`} target="_blank" rel="noreferrer">{s.kind}</a> : s.kind}</td>
                  <td>{s.spec ? <Link to={`?${new URLSearchParams({ tab: 'packages', source: `${s.kind}:${s.spec}` })}`} onClick={() => setSelected(new Set())}>{s.spec}</Link> : '—'}</td><td>{s.last_run ?? 'never'}</td>
                  <td>{s.last_status}{s.last_error && <span className="error"> {s.last_error}</span>}</td>
                  <td>
                    <button onClick={() => run(async () => { await api.runSource(s.id) }, 'Check started — refresh in a moment')}>Check now</button>{' '}
                    <button onClick={() => run(async () => { await api.deleteSource(s.id); await load() })}>Remove</button>
                  </td>
                </tr>
              ))}
              {sources.length > 0 && srcPg.total === 0 && <tr><td colSpan={5} className="muted">No matches.</td></tr>}
              {sources.length === 0 && <tr><td colSpan={5} className="muted">No sources.</td></tr>}
            </tbody>
          </table>
          <Pager {...srcPg} />
          <form className="row" onSubmit={(ev) => { ev.preventDefault(); run(async () => { await api.addSource(slug, src.kind, src.spec); setSrc({ ...src, spec: '' }); await load() }) }}>
            <select value={src.kind} onChange={(e) => setSrc({ ...src, kind: e.target.value })}>
              <option value="github">GitHub release</option>{!deb && <option value="plex">Plex Media Server</option>}
            </select>
            {src.kind === 'github' && <input value={src.spec} onChange={(e) => setSrc({ ...src, spec: e.target.value })} placeholder="owner/name or github.com URL" required />}
            <button>Add source</button>
          </form>
          {pkgs.length === 0 && sources.length === 0 && (
            <p><button onClick={() => { setMirrorFor(slug); setTab('mirror') }}>Make this a mirror</button></p>
          )}
        </>
      )}

      {tab === 'mirror' && <MirrorPanel slug={slug} deb={deb} next={next?.name} metaVars={repo.meta_vars} metaSlug={repo.meta} onChanged={load} />}
      {/* batches promoted into a later stage (or left on a former mirror) stay promotable */}
      {tab === 'batches' && (
        <BatchTable batches={batches} next={next?.name} onPromote={(b) => next && confirm(`Promote every package from batch ${b.id} to ${next.name}?`) && run(async () => {
          const r = await api.promoteBatch(slug, b.id)
          await load()
          setMsg(`Promoted ${r.promoted.length} to ${r.to}` + (r.skipped.length ? `, ${r.skipped.length} already there` : ''))
        })} />
      )}
      {tab === 'pipeline' && <>
      <div className="row">
        {repo.previous && <button onClick={() => run(async () => { await api.setPrevious(slug, null); await load() })}>Unlink from {repo.previous}</button>}
        {!isRelease && <button onClick={() => confirm(`Delete repo ${slug} and its files?`) && run(async () => { await api.deleteRepo(slug); nav('/') })}>Delete repo</button>}
      </div>
      <p className="muted">{isRelease ? <>Destroy this release from <Link to={`/repos/${repo.meta}`}>{repo.meta}</Link>.</> : isMeta ? 'A meta repo can be deleted once all its releases are destroyed.' : "A repo in the middle of a chain can't be deleted until it's unlinked."}</p>
      </>}

      {tab === 'activity' && <>
      <ul className="audit">
        {auditPg.items.map((a) => <li key={a.id}><span className="muted">{a.at}</span> {a.action} <code>{a.detail}</code> <span className="muted">by {a.actor}</span></li>)}
        {audit.length === 0 && <li className="muted">Nothing yet.</li>}
      </ul>
      <Pager {...auditPg} />
      {audit.length >= 100 && <p className="muted">Shows the newest 100 events.</p>}
      </>}
    </>
  )
}
