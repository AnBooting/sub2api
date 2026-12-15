export interface AuditAccount {
  id: number
  name: string
  platform: string
  groups: string[]
  rate: number
  declared: number | null
  purchase_price: number | null
  sale_price: number | null
  samples: {
    request_id: string | null
    model: string
    group: string
    base: number
    rate: number
    sale_rate: number
    charged: number
    at: string
  }[]
}

// Paste two spreadsheet columns, never pass the bill to the server.
export function parseBill(text: string) {
  const amounts = new Map<string, number>()
  for (const [index, line] of text.split(/\r?\n/).entries()) {
    if (!line.trim()) continue
    const cells = line.split('\t').map(cell => cell.trim())
    const [id, value] = cells
    if (cells.length !== 2 || !id || amounts.has(id) || !/^\d+(\.\d+)?$/.test(value) || !Number.isFinite(Number(value))) {
      throw new SyntaxError(String(index + 1))
    }
    amounts.set(id, Number(value))
  }
  return amounts
}

function percent(difference: number, base: number) {
  return base === 0 ? null : difference / base * 100
}

// Compare decimal products as integers so an exact threshold is not flagged.
function decimal(value: number) {
  const [mantissa, exponent = '0'] = String(value).split('e')
  const [whole, fraction = ''] = mantissa.split('.')
  return { digits: BigInt(whole + fraction), scale: fraction.length - Number(exponent) }
}

function exceeds(actual: number, rate: number, tolerance: number, base = 1) {
  const a = decimal(actual), r = decimal(rate), b = decimal(base)
  const scale = Math.max(a.scale, r.scale + b.scale)
  const paid = a.digits * BigInt(10) ** BigInt(scale - a.scale) * BigInt(100)
  const expected = r.digits * b.digits * BigInt(10) ** BigInt(scale - r.scale - b.scale)
  return paid > expected * BigInt(100 + tolerance) || paid < expected * BigInt(100 - tolerance)
}

export function auditAccount(account: AuditAccount, bill: Map<string, number>, tolerance: number, buy?: number, sell?: number) {
  let estimate = 0, expected = 0, paid = 0, sales = 0, matched = 0, outliers = 0, basis = 0
  let sampleProfit = 0, rateSales = 0, rateProfit = 0
  const samples = account.samples.map(sample => {
    const cost = sample.base * sample.rate
    const debit = sample.request_id ? bill.get(sample.request_id) : undefined
    const outlier = debit !== undefined && exceeds(debit, sample.rate, tolerance, sample.base)
    const projectedSale = sample.base * sample.sale_rate
    const delta = projectedSale - cost
    rateSales += projectedSale
    rateProfit += delta
    estimate += cost
    if (debit !== undefined) {
      matched++
      expected += cost
      basis += sample.base
      paid += debit
      sales += sample.charged
      if (outlier) outliers++
    }
    const grossProfit = buy !== undefined && sell !== undefined
      ? (sample.charged * sell - (debit ?? cost) * buy) / 10000 : null
    if (grossProfit !== null) sampleProfit += grossProfit
    return { ...sample, cost, debit, outlier, grossProfit, rateProfit: delta, rateMargin: percent(delta, projectedSale) }
  })
  const different = account.declared !== null && exceeds(account.declared, account.rate, tolerance)
  const state = outliers ? 'anomaly' : different ? 'different' : matched ? 'verified' : 'pending'
  const revenue = matched && sell !== undefined ? sales * sell / 10000 : null
  const profit = revenue !== null && buy !== undefined ? revenue - paid * buy / 10000 : null
  return {
    account, samples, state, different, estimate, matched, outliers, unmatched: bill.size - matched,
    rateSales, rateProfit, rateMargin: percent(rateProfit, rateSales),
    estimatedProfit: matched < samples.length && buy !== undefined && sell !== undefined ? sampleProfit : null,
    actual: matched ? paid : null, expected: matched ? expected : null,
    actualRate: basis ? paid / basis : null, deviation: percent(paid - expected, expected),
    revenue, profit, margin: profit === null || !revenue ? null : percent(profit, revenue)
  }
}

export function summarizeAudit(rows: ReturnType<typeof auditAccount>[]) {
  const sampled = rows.filter(row => row.samples.length > 0)
  const estimate = sampled.length ? sampled.reduce((sum, row) => sum + row.estimate, 0) : null
  const rateSales = sampled.reduce((sum, row) => sum + row.rateSales, 0)
  const rateProfit = sampled.length ? sampled.reduce((sum, row) => sum + row.rateProfit, 0) : null
  const identifiable = sampled.reduce((sum, row) => sum + row.samples.filter(sample => sample.request_id).length, 0)
  const estimatedProfit = sampled.some(row => row.estimatedProfit !== null) &&
    sampled.every(row => row.estimatedProfit !== null || (row.matched === row.samples.length && row.profit !== null))
    ? sampled.reduce((sum, row) => sum + (row.estimatedProfit ?? row.profit!), 0) : null
  const checked = rows.filter(row => row.matched > 0)
  const matched = checked.reduce((sum, row) => sum + row.matched, 0)
  const priced = matched && checked.every(row => row.profit !== null)
  const profit = priced ? checked.reduce((sum, row) => sum + row.profit!, 0) : null
  const revenue = priced ? checked.reduce((sum, row) => sum + row.revenue!, 0) : null
  return {
    rateProfit, rateMargin: rateProfit === null ? null : percent(rateProfit, rateSales),
    estimate, identifiable, estimatedProfit, matched, profit, margin: profit === null || !revenue ? null : percent(profit, revenue),
    actual: matched ? checked.reduce((sum, row) => sum + row.actual!, 0) : null,
    expected: matched ? checked.reduce((sum, row) => sum + row.expected!, 0) : null,
    samples: rows.reduce((sum, row) => sum + row.samples.length, 0),
    alerts: rows.filter(row => row.different || row.outliers).length
  }
}
