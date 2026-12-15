import { describe, expect, it } from 'vitest'
import { auditAccount, parseBill, summarizeAudit, type AuditAccount } from '../upstreamAudit'

const account: AuditAccount = {
  id: 7, name: 'Alpha', platform: 'openai', groups: ['Team'], rate: 0.25, declared: 0.25, purchase_price: null, sale_price: null,
  samples: [
    { request_id: 'A', model: 'alpha', group: 'Team', base: 100, rate: 0.2, sale_rate: 0.4, charged: 40, at: '2026-11-01T15:45:00Z' },
    { request_id: 'B', model: 'beta', group: 'Team', base: 10, rate: 1, sale_rate: 2, charged: 20, at: '2026-11-01T12:45:00Z' },
    { request_id: null, model: 'beta', group: 'Team', base: 50, rate: 1, sale_rate: 1, charged: 50, at: '2026-11-01T11:45:00Z' }
  ]
}

describe('upstream rate audit', () => {
  it('weights historical rate margins by projected sales, independent of prices, debits and local charges', () => {
    const sample = { ...account.samples[0], request_id: null, charged: 0 }
    const pending = auditAccount({ ...account, samples: [sample, account.samples[2]] }, new Map(), 5)
    expect(pending.samples.map(s => s.rateProfit)).toEqual([20, 0])
    expect(pending.rateProfit).toBe(20)
    expect(pending.samples.map(s => s.rateMargin)).toEqual([50, 0])
    expect(pending.rateMargin).toBeCloseTo(100 * 20 / 90)
    expect(pending.margin).toBeNull()
    const loss = auditAccount({ ...account, id: 8, samples: [{ ...account.samples[1], sale_rate: 0.5 }] }, parseBill('B\t0'), 5, 25, 50)
    expect(loss.rateProfit).toBe(-5)
    expect(loss.rateMargin).toBe(-100)
    expect(loss.margin).toBe(100)
    expect(summarizeAudit([pending, loss]).rateProfit).toBe(15)
    expect(summarizeAudit([pending, loss]).rateMargin).toBeCloseTo(100 * 15 / 95)
  })
  it('keeps free requests in costs without inventing a margin on zero sales', () => {
    const free = auditAccount({ ...account, samples: [{ ...account.samples[0], sale_rate: 0, charged: 0 }] }, new Map(), 5)
    expect(free.samples[0].rateMargin).toBeNull()
    expect(free.rateProfit).toBe(-20)
    expect(free.rateMargin).toBeNull()
    expect(summarizeAudit([]).rateProfit).toBeNull()
    expect(summarizeAudit([]).rateMargin).toBeNull()
    expect(summarizeAudit([free]).rateMargin).toBeNull()
    const paid = auditAccount({ ...account, samples: [account.samples[0]] }, new Map(), 5)
    expect(summarizeAudit([free, paid]).rateMargin).toBe(0)
  })
  it('separates page estimates, unique IDs and matched charges, including zero', () => {
    const pending = auditAccount(account, new Map(), 5, 5000, 10000)
    expect(summarizeAudit([pending])).toMatchObject({ estimate: 80, identifiable: 2, estimatedProfit: 70, actual: null, expected: null, profit: null })
    const billed = auditAccount(account, parseBill('A\t0'), 5, 5000, 10000)
    expect(summarizeAudit([billed])).toMatchObject({ estimate: 80, actual: 0, expected: 20, profit: 40, estimatedProfit: 80 })
    expect(summarizeAudit([billed, auditAccount(account, new Map(), 5)]).estimatedProfit).toBeNull()
    expect(summarizeAudit([])).toMatchObject({ estimate: null, estimatedProfit: null })
    expect(summarizeAudit([auditAccount({ ...account, samples: [{ ...account.samples[0], base: 0 }] }, new Map(), 5)]).estimate).toBe(0)
  })
  it('uses the historical purchase rate across groups and replaces only matched costs with debits', () => {
    const samples = account.samples.slice(0, 2).map((s, i) => ({
      ...s, group: ['Fast', 'Long'][i], base: 100, rate: 0.07, sale_rate: [0.1, 0.12][i], charged: [10, 12][i]
    }))
    const historical = { ...account, rate: 1, declared: 0.5, samples }
    const row = auditAccount(historical, new Map(), 5, 10000, 10000)
    expect(row.samples[0].grossProfit).toBeCloseTo(3)
    expect(row.samples[1].grossProfit).toBeCloseTo(5)
    expect(row.estimatedProfit).toBeCloseTo(8)
    expect(row.profit).toBeNull()
    const partial = auditAccount(historical, parseBill('A\t18'), 5, 5000, 10000)
    expect(partial.profit).toBe(1)
    expect(partial.samples[0].grossProfit).toBe(1)
    expect(partial.estimatedProfit).toBeCloseTo(9.5)
    expect(auditAccount(historical, new Map(), 5, 5000).estimatedProfit).toBeNull()
    expect(auditAccount(historical, parseBill('A\t0\nB\t8'), 5, 5000, 10000).estimatedProfit).toBeNull()
  })
  it('does not turn estimates or declarations into debits or profit', () => {
    const row = auditAccount(account, new Map(), 5)
    expect(row.state).toBe('pending')
    expect(row.estimate).toBe(80)
    expect(row.actual).toBeNull()
    expect(row.profit).toBeNull()
    expect(auditAccount({ ...account, declared: 0.35 }, new Map(), 5).state).toBe('different')
    expect(auditAccount({ ...account, declared: null }, new Map(), 5).state).toBe('pending')
  })
  it('compares only matched IDs using historical rates and computes weighted totals', () => {
    const a = auditAccount(account, parseBill('A\t24\r\nother\t8'), 5, 5000, 10000)
    expect(a).toMatchObject({ state: 'anomaly', matched: 1, unmatched: 1, expected: 20, actual: 24, profit: 28, revenue: 40 })
    expect(a.deviation).toBeCloseTo(20)
    const b = auditAccount({ ...account, id: 8 }, parseBill('B\t10'), 5, 10000, 10000)
    expect(b.state).toBe('verified')
    const total = summarizeAudit([a, b])
    expect(total.matched).toBe(2)
    expect(total.actual).toBe(34)
    expect(total.expected).toBe(30)
    expect(total.profit).toBe(38)
    expect(total.margin).toBeCloseTo(100 * 38 / 60)
    expect(summarizeAudit([a, auditAccount(account, parseBill('A\t10'), 5)]).profit).toBeNull()
  })
  it('does not net out overcharges, treats zero as a real amount and never divides by zero', () => {
    const row = auditAccount(account, parseBill('A\t30\nB\t0'), 5)
    expect(row.deviation).toBe(0)
    expect(row.state).toBe('anomaly')
    expect(row.outliers).toBe(2)
    const free = { ...account, samples: [{ ...account.samples[0], rate: 0, charged: 0 }] }
    expect(auditAccount(free, parseBill('A\t0'), 5).state).toBe('verified')
    expect(auditAccount(free, parseBill('A\t1'), 5, 1, 1)).toMatchObject({ state: 'anomaly', deviation: null, margin: null })
    expect(auditAccount(account, parseBill('A\t21'), 5).state).toBe('verified')
  })
  it('only flags decimal charges and declared rates strictly outside the threshold', () => {
    const fractional = { ...account, rate: 0.3, declared: 0.315,
      samples: [{ ...account.samples[0], base: 1, rate: 0.3 }] }
    for (const amount of ['0.315', '0.285']) {
      expect(auditAccount(fractional, parseBill(`A\t${amount}`), 5).state).toBe('verified')
    }
    const tiny = { ...account, samples: [{ ...account.samples[0], base: 1e-7, rate: 0.3 }] }
    expect(auditAccount(tiny, parseBill('A\t0.0000000315'), 5).state).toBe('verified')
    expect(auditAccount(fractional, parseBill('A\t0.315001'), 5).state).toBe('anomaly')
  })
  it.each(['A\t1\nA\t2', 'A\t', 'A\t-1', 'A\tNaN', 'A\t0x10', 'A\t10\t4', '\t2'])('rejects malformed or duplicate bill rows: %s', text => {
    expect(() => parseBill(text)).toThrow()
  })
})
