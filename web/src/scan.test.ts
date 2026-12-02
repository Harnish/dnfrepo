import { describe, expect, it } from 'vitest'
import { anyPending, scanLabel } from './scan'

describe('scan', () => {
  it('labels every status', () => {
    expect(scanLabel('')).toBe('not scanned')
    expect(scanLabel('fail')).toBe('findings')
    expect(scanLabel('error')).toBe('scan error')
  })
  it('spots pending rows', () => {
    expect(anyPending([{ scan: 'pass' }, { scan: 'pending' }])).toBe(true)
    expect(anyPending([{ scan: 'pass' }, { scan: '' }])).toBe(false)
  })
})
