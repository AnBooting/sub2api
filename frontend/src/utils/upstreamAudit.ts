export interface AuditSample {
  request_id: string | null
  id_status: 'unique' | 'missing' | 'duplicate'
  model: string
  group: string
  base: string
  rate: string | null
  sale_rate: string
  charged: string
  at: string
}

export interface AuditAccount {
  id: number
  name: string
  platform: string
  groups: string[]
  rate: string
  declared: string | null
  purchase_price?: string | null
  sale_price?: string | null
  samples: AuditSample[]
}

// Fixed-point scale covers cost (10) × price (10) / 10000 and cost × snapshot (4).
const places = 24
const unit = BigInt(10) ** BigInt(places)
const zero = BigInt(0)
const hundred = BigInt(100)
const abs = (n: bigint) => n < zero ? -n : n

function fixed(text: string) {
  const [whole, fraction = ''] = text.split('.')
  return BigInt(whole + fraction.padEnd(places, '0'))
}

function format(value: bigint, scale = places) {
  const digits = abs(value).toString().padStart(scale + 1, '0')
  const fraction = digits.slice(-scale).replace(/0+$/, '')
  return (value < zero ? '-' : '') + digits.slice(0, -scale) + (fraction ? `.${fraction}` : '')
}

// Only displayed ratios can be inexact. Always mark a nonzero remainder.
function ratio(n: bigint, d: bigint) {
  if (d === zero) return null
  const scaled = n * BigInt(10) ** BigInt(18)
  const result = format(scaled / d, 18)
  return scaled % d === zero ? result : `${n < zero && result === '0' ? '-' : ''}${result}…`
}

export function validAmount(value: string) {
  return /^\d{1,10}(?:\.\d{1,10})?$/.test(value)
}

export function parseBill(text: string) {
  const amounts = new Map<string, string>()
  for (const [index, line] of text.split(/\r?\n/).entries()) {
    if (!line.trim()) continue
    const cells = line.split('\t').map(cell => cell.trim())
    const [id, amount] = cells
    if (cells.length !== 2 || !id || amounts.has(id) || !validAmount(amount)) {
      throw new SyntaxError(String(index + 1))
    }
    amounts.set(id, amount)
  }
  return amounts
}

export function auditAccount(account: AuditAccount, bill: ReadonlyMap<string, string>, tolerance: number, buy?: string, sell?: string) {
  let estimate = zero, expected = zero, paid = zero, sales = zero, basis = zero
  let rateSales = zero, rateProfit = zero, rateSamples = 0
  let matched = 0, outliers = 0, missing = 0, duplicate = 0, noRate = 0, excluded = 0
  const threshold = BigInt(tolerance)
  const samples = account.samples.map(sample => {
    const base = fixed(sample.base)
    const cost = sample.rate === null ? base : base * fixed(sample.rate) / unit
    estimate += cost
    const sale = sample.sale_rate && sample.rate !== null ? base * fixed(sample.sale_rate) / unit : null
    const delta = sale === null ? null : sale - cost
    if (sale !== null && delta !== null) {
      rateSales += sale
      rateProfit += delta
      rateSamples++
    }
    if (sample.id_status === 'missing') missing++
    if (sample.id_status === 'duplicate') duplicate++
    if (sample.rate === null) noRate++
    const eligible = sample.id_status === 'unique' && sample.rate !== null && sample.request_id
    if (!eligible) excluded++
    const debit = eligible ? bill.get(eligible) ?? null : null
    const difference = debit === null ? null : fixed(debit) - cost
    const outlier = difference !== null && abs(difference) * hundred > cost * threshold
    if (debit !== null) {
      matched++
      if (outlier) outliers++
      expected += cost
      basis += base
      paid += fixed(debit)
      sales += fixed(sample.charged)
    }
    return {
      ...sample, rateProfit: delta === null ? null : format(delta), rateMargin: sale === null || delta === null ? null : ratio(delta * hundred, sale), cost: format(cost), debit, outlier,
      difference: difference === null ? null : format(difference),
      limit: format(cost * threshold / hundred),
      deviation: difference === null ? null : ratio(difference * hundred, cost)
    }
  })
  const local = fixed(account.rate)
  const different = account.declared !== null && abs(fixed(account.declared) - local) * hundred > local * threshold
  const state = outliers ? 'anomaly' : different ? 'different' : matched ? 'verified' : 'pending'
  const revenue = matched && sell ? sales * fixed(sell) / (unit * BigInt(10000)) : null
  const purchase = matched && buy ? paid * fixed(buy) / (unit * BigInt(10000)) : null
  const profit = revenue === null || purchase === null ? null : revenue - purchase
  return {
    account, samples, rateSamples, rateSales, rateProfit, state, different, estimate: format(estimate), matched, outliers, unmatched: bill.size - matched,
    excluded, missing, duplicate, noRate, actual: matched ? format(paid) : null, expected: matched ? format(expected) : null,
    actualRate: ratio(paid, basis), deviation: ratio((paid - expected) * hundred, expected),
    revenue: revenue === null ? null : format(revenue), purchase: purchase === null ? null : format(purchase),
    profit: profit === null ? null : format(profit),
    margin: profit === null || revenue === null ? null : ratio(profit * hundred, revenue)
  }
}

export function summarizeAudit(rows: ReturnType<typeof auditAccount>[]) {
  const checked = rows.filter(row => row.matched > 0)
  function total(key: 'actual' | 'expected' | 'revenue' | 'profit') {
    let sum = zero
    for (const row of checked) {
      const value = row[key]
      if (value === null) return null
      sum += fixed(value)
    }
    return checked.length ? format(sum) : null
  }
  const rateSales = rows.reduce((sum, row) => sum + row.rateSales, zero)
  const rateProfit = rows.reduce((sum, row) => sum + row.rateProfit, zero)
  const sampled = rows.some(row => row.rateSamples > 0)
  const profit = total('profit')
  const revenue = total('revenue')
  return {
    rateProfit: sampled ? format(rateProfit) : null,
    rateMargin: sampled ? ratio(rateProfit * hundred, rateSales) : null,
    estimate: rows.some(row => row.samples.length) ? format(rows.reduce((sum, row) => sum + fixed(row.estimate), zero)) : null,
    actual: total('actual'), expected: total('expected'), profit,
    margin: profit === null || revenue === null ? null : ratio(fixed(profit) * hundred, fixed(revenue)),
    matched: checked.reduce((sum, row) => sum + row.matched, 0),
    samples: rows.reduce((sum, row) => sum + row.samples.length, 0),
    alerts: rows.filter(row => row.different || row.outliers).length
  }
}
