import { expect, test } from 'vitest'
import { needsGitHubToken } from './github'

test('asks for a token only when rate limited without one', () => {
  expect(needsGitHubToken(null)).toBe(false)
  expect(needsGitHubToken({ rate_limited: 0, token: false })).toBe(false)
  expect(needsGitHubToken({ rate_limited: 3, token: true })).toBe(false)
  expect(needsGitHubToken({ rate_limited: 3, token: false })).toBe(true)
})
