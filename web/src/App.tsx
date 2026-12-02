import { useEffect, useState } from 'react'
import { Link, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { api, GitHubStatus, setUnauthorizedHandler } from './api'
import { needsGitHubToken } from './github'
import Login from './pages/Login'
import Repos from './pages/Repos'
import RepoDetail from './pages/RepoDetail'
import Users from './pages/Users'
import Tokens from './pages/Tokens'
import Help from './pages/Help'
import Registry from './pages/Registry'
import RegistryRepo from './pages/RegistryRepo'
import PushTokens from './pages/PushTokens'
import RegistryPublic from './pages/RegistryPublic'
import { GitHubTokenBanner } from './pages/GitHubToken'
import { isOpenPath } from './registry'

export default function App() {
  const nav = useNavigate()
  const loc = useLocation()
  const [email, setEmail] = useState<string | null>(null)
  const [checked, setChecked] = useState(false)
  const [version, setVersion] = useState('')
  const [github, setGitHub] = useState<GitHubStatus | null>(null)
  const open = isOpenPath(loc.pathname)

  useEffect(() => {
    setUnauthorizedHandler(() => { setEmail(null); if (!open) nav('/login') })
  }, [nav, open])

  useEffect(() => {
    api.me().then((m) => setEmail(m.email)).catch(() => {}).finally(() => setChecked(true))
  }, [])

  useEffect(() => {
    if (email) api.version().then((v) => setVersion(v.version)).catch(() => {})
  }, [email])

  useEffect(() => {
    if (email && !open) api.githubStatus().then(setGitHub).catch(() => {})
  }, [email, open, loc.pathname])

  if (!checked) return <p className="muted pad">Loading…</p>
  if (!email && !open) return <Navigate to="/login" replace />

  return (
    <>
      {email && (
        <header>
          <strong>dnfrepo</strong>
          <nav>
            <Link to="/">Repos</Link>
            <Link to="/registry">Registry</Link>
            <Link to="/users">Repo users</Link>
            <Link to="/push-tokens">Push tokens</Link>
            <Link to="/tokens">API tokens</Link>
            <Link to="/help">Help</Link>
          </nav>
          <span className="spacer" />
          <span className="muted">{email}</span>
          <button onClick={async () => { await api.logout(); setEmail(null); nav('/login') }}>Log out</button>
        </header>
      )}
      <main>
        {email && !open && github && needsGitHubToken(github) && <GitHubTokenBanner count={github.rate_limited} />}
        <Routes>
          <Route path="/login" element={<Login />} />
          <Route path="/browse/registry" element={<RegistryPublic />} />
          <Route path="/" element={<Repos />} />
          <Route path="/repos/:slug" element={<RepoDetail />} />
          <Route path="/registry" element={<Registry />} />
          <Route path="/registry/repo" element={<RegistryRepo />} />
          <Route path="/push-tokens" element={<PushTokens />} />
          <Route path="/users" element={<Users />} />
          <Route path="/tokens" element={<Tokens />} />
          <Route path="/help" element={<Help />} />
        </Routes>
      </main>
      {email && version && <footer className="muted small">dnfrepo {version}</footer>}
    </>
  )
}
