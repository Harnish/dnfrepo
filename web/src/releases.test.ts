import { describe, expect, it } from 'vitest'
import type { Repo } from './api'
import { addSummary, releaseName, urlVars, valuesOf } from './releases'

describe('releases', () => {
  it('finds the variables of a URL', () => {
    expect(urlVars('https://h/fedora-$releasever-stable/${basearch}/$releasever/')).toEqual(['basearch', 'releasever'])
    expect(urlVars('https://h/x/')).toEqual([])
  })
  it('names a release by what it has', () => {
    expect(releaseName({ release: '44', arch: 'x86_64' })).toBe('44 x86_64')
    expect(releaseName({ release: '44' })).toBe('44')
  })
  it('lists values once, newest first', () => {
    const rs = [{ release: '9' }, { release: '10', arch: 'x86_64' }, { release: '9' }] as Repo[]
    expect(valuesOf(rs, 'release')).toEqual(['10', '9'])
    expect(valuesOf(rs, 'arch')).toEqual(['x86_64'])
  })
  it('reports what was and was not added', () => {
    expect(addSummary({ created: [{ release: '45', arch: '' }], failed: [{ release: '46', arch: '', error: 'status 404' }] }))
      .toBe('Added 45; first sync started. 46 not added: status 404')
    expect(addSummary({})).toBe('')
  })
})
