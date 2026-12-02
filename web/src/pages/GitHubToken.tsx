/** How an admin gets a GitHub token and gives it to the server. Shown in the banner and on Help. */
export const githubTokenSteps: React.ReactNode[] = [
  <>On GitHub, open <a href="https://github.com/settings/personal-access-tokens/new" target="_blank" rel="noreferrer">Settings → Developer settings → Fine-grained tokens → Generate new token</a>.</>,
  <>Name it (for example <code>dnfrepo</code>) and set an expiration. Under <em>Repository access</em> choose <em>Public repositories</em> and add no permissions. Click <em>Generate token</em> and copy it.</>,
  <>Set it as <code>GITHUB_TOKEN</code> on the server, from a secret. Docker: <code>-e GITHUB_TOKEN</code>. Kubernetes: <code>kubectl create secret generic dnfrepo-github --from-literal=GITHUB_TOKEN=…</code>, then reference it in the deployment's <code>env</code> (Helm: <code>extraEnv</code>).</>,
  <>Restart dnfrepo. Sources are checked again about a minute after startup, or use <em>Check now</em>. Replace the token before it expires.</>,
]

export function GitHubTokenBanner({ count }: { count: number }) {
  return (
    <section className="card notice" role="alert">
      <strong>GitHub is refusing requests: rate limit reached</strong>
      <p>{count} GitHub source{count === 1 ? '' : 's'} could not be checked. Without a token GitHub allows 60 requests an hour per IP address; with one, 5,000.</p>
      <details>
        <summary>How to get and add a GitHub token</summary>
        <ol>{githubTokenSteps.map((s, i) => <li key={i}>{s}</li>)}</ol>
      </details>
    </section>
  )
}
