import type { GitHubStatus } from './api'

/** GitHub is refusing source checks and the server has no token to raise the limit. */
export function needsGitHubToken(s: GitHubStatus | null): boolean {
  return !!s && s.rate_limited > 0 && !s.token
}
