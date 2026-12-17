import { describe, expect, it } from 'vitest'
import { auditAccount, parseBill, summarizeAudit, type AuditAccount, type AuditSample } from '../upstreamAudit'

function sample(request_id: string | null, base: string, rate: string | null, charged = '1'): AuditSample {
  return { request_id, id_status: request_id ? 'unique' : 'missing', base, rate, charged,
    model: 'M', group: 'G', at: '2026-12-13T00:00:00Z' }
}

const account: AuditAccount = {
  id: 10, name: 'Alpha', platform: 'openai', groups: ['G'], rate: '2', declared: null,
  samples: [sample('R', '8', '0.5', '6'), sample('S', '2', '2', '3'), sample(null, '50', '0.25', '90')]
}
const run = (text: string, samples = account.samples, buy = '5000', sell = '10000') =>
  auditAccount({ ...account, samples }, parseBill(text), 5, buy, sell)
const single = (amount: string, base = '1', rate = '1') => run(`R\t${amount}`, [sample('R', base, rate)])

describe('upstream rate audit', () => {
  it('preserves the last decimal place on large debits above the threshold', () => {
    const row = single('1050000.0000000001', '1000000')
    expect(row).toMatchObject({ state: 'anomaly', actual: '1050000.0000000001', deviation: '5.00000000000001' })
    expect(row.samples[0]).toMatchObject({ difference: '50000.0000000001', limit: '50000', outlier: true })
  })
  it('explains a tiny excess without rounding the amount to the boundary', () => {
    expect(single('1.0500000001')).toMatchObject({ state: 'anomaly', actual: '1.0500000001', deviation: '5.00000001' })
    expect(single('1.05')).toMatchObject({ state: 'verified', deviation: '5' })
  })
  it('balances fractional purchases and sales exactly, including page totals', () => {
    const items = [sample('R', '0.4', '1', '0.1'), sample('S', '0.4', '1', '0.7')]
    const flat = run('R\t0.4\nS\t0.4', items, '10000')
    expect(flat).toMatchObject({ revenue: '0.8', profit: '0', margin: '0' })
    const a = run('R\t0.4', items, '10000')
    const b = run('S\t0.4', items, '10000')
    expect(summarizeAudit([a, b])).toMatchObject({ profit: '0', margin: '0' })
    expect(run('R\t0.0000000001', items, '0.0000000001', '0').profit).toBe('-0.000000000000000000000001')
  })
  it('distinguishes estimates, declarations and actual debits', () => {
    expect(run('')).toMatchObject({ state: 'pending', actual: null, profit: null, estimate: '20.5', matched: 0 })
    const compare = (declared: string) => auditAccount({ ...account, declared }, new Map(), 5).state
    expect(compare('2.1')).toBe('pending')
    expect(compare('2.10000000000000000001')).toBe('different')
    expect(compare('1.89')).toBe('different')
  })
  it('uses historical rates and unique IDs, pricing matched credits per ten thousand', () => {
    const one = run('R\t4\r\nextra\t80')
    expect(one).toMatchObject({ matched: 1, expected: '4', actual: '4', actualRate: '0.5', unmatched: 1, revenue: '6', profit: '4' })
    const second = auditAccount({ ...account, id: 11 }, parseBill('S\t4'), 5, '10000', '10000')
    expect(summarizeAudit([one, second, run('')])).toMatchObject({
      matched: 2, samples: 9, profit: '3', actual: '8', expected: '8', margin: '33.333333333333333333…'
    })
    for (const incomplete of [auditAccount(account, parseBill('S\t4'), 5, '1'), auditAccount(account, parseBill('S\t4'), 5, undefined, '1')]) {
      expect(summarizeAudit([one, incomplete])).toMatchObject({ profit: null, margin: null })
    }
  })
  it('excludes missing snapshots, missing IDs and duplicates even outside the returned window', () => {
    const row = run('R\t4\nS\t40', [sample('R', '8', null), { ...sample('S', '2', '2'), id_status: 'duplicate' }, sample(null, '3', '1')])
    expect(row).toMatchObject({ state: 'pending', estimate: '15', matched: 0, unmatched: 2, missing: 1, duplicate: 1,
      noRate: 1, excluded: 3, actual: null, expected: null, profit: null, outliers: 0 })
    expect(row.samples[0]).toMatchObject({ cost: '8', rate: null, debit: null })
    expect(row.samples[1].debit).toBeNull()
  })
  it('does not offset opposing outliers and weights the rate by the matched basis', () => {
    expect(run('R\t3\nS\t5')).toMatchObject({ deviation: '0', actualRate: '0.8', outliers: 2, state: 'anomaly' })
  })
  it('treats zero as real input and leaves ratios undefined for zero denominators', () => {
    expect(single('0.1', '2', '0')).toMatchObject({ state: 'anomaly', deviation: null })
    expect(single('0', '0')).toMatchObject({ state: 'verified', actualRate: null })
    expect(run('R\t4', account.samples, '0', '0')).toMatchObject({ profit: '0', margin: null })
  })
  it('preserves full product precision at both strict tolerance boundaries', () => {
    expect(['0.285', '0.315', '0.3150000001', '0.2849999999'].map(n => single(n, '1', '0.3').outliers)).toEqual([0, 0, 1, 1])
    expect(single('0', '0.0000000001', '0.0001')).toMatchObject({ expected: '0.00000000000001', state: 'anomaly' })
  })
  it('reports the original duplicate line including blank lines', () => {
    expect(() => parseBill('R\t4\n\n R \t5')).toThrow(/^3$/)
  })
  it.each(['R\t', 'R\t-1', 'R\tNaN', 'R\t1e9', 'R\t0x10', 'R\t10\t4', '\t2', 'R\t10000000000', 'R\t0.00000000001'])('rejects invalid line %s', text => {
    expect(() => parseBill(text)).toThrow(SyntaxError)
  })
})
