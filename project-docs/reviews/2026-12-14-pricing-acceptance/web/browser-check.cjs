// Run from the repository root after a Vite build (see the accompanying acceptance note).
// Synthetic data only: all documents, assets and API responses are fulfilled in-process.
const path = require('node:path')
const assert = require('node:assert/strict')
const { chromium, expect } = require(path.resolve('frontend/node_modules/@playwright/test'))
const root = path.resolve(process.argv[2] || path.join(__dirname, '../runtime/audit-dist'))
const origin = 'http://upstream-audit.invalid'
const target = origin + '/admin/channels/upstream-audit'
const operator = { id: 1, role: 'admin', status: 'active', username: 'Review', email: 'review@example.invalid', run_mode: 'standard' }
const sample = (id, base, rate = '1', charged = '1', status = 'unique') => ({
  request_id: id, id_status: status, base, rate, charged, model: 'test-model', group: 'Test', at: '2026-12-12T14:30:00Z'
})
const accounts = [
  [sample('big', '1000000'), sample('small', '1'), sample('exact', '1'), sample('unknown', '2', null),
    sample('dupe', '3', '1', '3', 'duplicate'), sample(null, '4', '1', '4', 'missing')],
  [sample('A', '0.4', '1', '0.1'), sample('B', '0.4', '1', '0.7')]
].map((samples, i) => ({ id: i + 1, platform: 'deepseek', name: ['Precision', 'Balanced'][i],
  rate: '1', declared: '1', samples, groups: ['Test'] }))
const bill = 'big\t1050000.0000000001\nsmall\t1.0500000001\nexact\t1.05\nunknown\t2\ndupe\t3\nlocal-only-marker\t0'
const sentinel = /local-only-marker|1050000[.]0000000001|1[.]0500000001/
async function run() {
  const browser = await chromium.launch({ channel: process.env.E2E_BROWSER_CHANNEL || 'chrome', headless: true })
  const ctx = await browser.newContext({ serviceWorkers: 'block', viewport: { width: 1440, height: 990 }, locale: 'zh-CN' })
  const page = await ctx.newPage()
  page.setDefaultTimeout(8000)
  const errors = [], leaks = [], queries = []
  let extraPage = true, nextFails = false
  page.on('pageerror', e => errors.push(e.message.slice(0, 120)))
  await ctx.addInitScript(user => {
    // The fake origin never has a server; initialize only this disposable test context.
    localStorage.setItem('auth_token', 'fixture-only')
    localStorage.setItem('auth_user', JSON.stringify(user))
  }, operator)
  await ctx.route('**/*', async route => {
    const req = route.request(), url = new URL(req.url()), p = url.pathname
    if (sentinel.test(decodeURIComponent(req.url()) + (req.postData() || '') + JSON.stringify(req.headers()))) leaks.push(req.method())
    if (url.origin !== origin) return route.abort()
    if (p.startsWith('/api/') || p.startsWith('/setup/')) {
      let data = {}
      if (p.endsWith('/auth/me')) data = operator
      else if (p.endsWith('/settings/public')) data = { site_name: 'Local review', registration_enabled: false, custom_menu_items: [] }
      else if (p.endsWith('/setup/status')) data = { needs_setup: false }
      else if (p.includes('compliance')) data = { required: false }
      else if (p.endsWith('/admin/usage/upstream-audit')) {
        const n = Number(url.searchParams.get('page'))
        queries.push({ n, search: url.searchParams.get('search'), method: req.method() })
        if (nextFails) {
          nextFails = false
          return route.fulfill({ status: 500, json: { code: 500, message: 'Synthetic error' } })
        }
        const items = n === 1 ? accounts : []
        data = { items, page: n, pages: extraPage && n === 1 ? 2 : 1, total: extraPage && n === 1 ? 13 : items.length || 2, page_size: 12 }
        if (n === 2) extraPage = false
      } else if (p.includes('announcements') || p.includes('subscriptions')) data = []
      return route.fulfill({ json: { code: 0, data } })
    }
    const file = req.resourceType() === 'document' ? 'index.html' : decodeURIComponent(p.slice(1))
    const abs = path.resolve(root, file)
    if (!abs.startsWith(root + path.sep)) return route.abort()
    try { return await route.fulfill({ path: abs }) } catch { return route.fulfill({ status: 404 }) }
  })
  const button = name => page.getByRole('button', { name, exact: true })
  const card = name => page.locator('.audit article').filter({ hasText: name })
  const open = async name => { await card(name).locator('button').click(); await expect(page.locator('#bill')).toBeVisible() }
  const close = async () => { await page.keyboard.press('Escape'); await expect(page.locator('#bill')).toHaveCount(0) }
  const apply = async () => { await button('应用并核验').click(); await expect(page.locator('#bill')).toHaveCount(0) }
  // Responsive navigation transitions briefly after a viewport change.
  const noOverflow = () => expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
    { timeout: 2500 }).toBeLessThanOrEqual(1)
  try {
    await page.goto(target, { waitUntil: 'domcontentloaded' })
    await expect(card('Precision')).toContainText('不可核验 3 笔')
    await expect(page.locator('.audit')).toContainText('不能作为到账凭证')
    await page.locator('#driver-popover-content .driver-popover-close-btn').click()
    await expect(page.locator('#driver-popover-content')).toHaveCount(0)
    await open('Precision')
    await expect(page.locator('#audit-bill')).toContainText('缺快照，按 ×1 估算')
    await expect(page.locator('#audit-bill')).toContainText('重复 ID')
    await page.locator('#bill').fill('big\t1\nbig\t2')
    await button('应用并核验').click()
    await expect(page.locator('#audit-bill [role=alert]')).toContainText('第 2 行')
    await page.locator('#bill').fill(bill)
    await apply()
    await expect(card('Precision')).toContainText('2 笔超出阈值')
    await expect(card('Precision')).toContainText('3 / 6')
    await open('Precision')
    const rows = page.locator('#audit-bill tbody tr')
    await expect(rows.nth(0)).toContainText('1050000.0000000001')
    await expect(rows.nth(0)).toContainText('5.00000000000001%')
    await expect(rows.nth(1)).toContainText('5.00000001%')
    await expect(rows.nth(2)).not.toContainText('超出阈值')
    for (let i = 3; i < 6; i++) await expect(rows.nth(i)).toContainText('未匹配')
    await noOverflow()
    await page.screenshot({ path: path.join(__dirname, 'audit-detail.png'), animations: 'disabled' })
    await close()
    console.log('PASS precise amounts, strict 5% boundary, invalid input, three exclusions')
    await open('Balanced')
    await page.locator('#bill').fill('A\t0.4\nB\t0.4')
    await page.locator('#buy').fill('10000')
    await page.locator('#sell').fill('10000')
    await apply()
    await expect(card('Balanced')).toContainText('¥0 · 0%')
    await page.locator('.audit select').selectOption('10')
    await expect(page.locator('.audit article.anomaly')).toHaveCount(0)
    await page.locator('.audit select').selectOption('5')
    await page.locator('.audit input[type=checkbox]').check()
    await expect(page.locator('.audit article')).toHaveCount(1)
    await page.locator('.audit input[type=checkbox]').uncheck()
    await button('下一页').click()
    await expect(page.locator('.audit nav')).toHaveCount(0)
    assert.deepEqual(queries.slice(-2).map(q => q.n), [2, 1])
    await expect(card('Balanced')).toContainText('¥0 · 0%')
    console.log('PASS zero margin, threshold switch, alert filter, empty-page recovery')
    await page.locator('.audit input[type=search]').fill('Test')
    await page.locator('.audit input[type=search]').press('Enter')
    await expect(page.locator('.audit input[type=search]')).toBeEnabled()
    assert.equal(queries.at(-1).search, 'Test')
    nextFails = true
    await button('重新核验').click()
    await expect(page.locator('.audit [role=alert]')).toBeVisible()
    await page.locator('.audit [role=alert] button').click()
    await expect(card('Precision')).toContainText('2 笔超出阈值')
    await open('Balanced')
    await button('清空账单').click()
    await expect(page.locator('#bill')).toHaveValue('')
    await expect(page.locator('#buy')).toHaveValue('')
    await expect(page.locator('#sell')).toHaveValue('10000')
    await close()
    await expect(card('Precision')).toContainText('2 笔超出阈值')
    await button('清空全部账单与单价').click()
    await open('Precision')
    await expect(page.locator('#bill')).toHaveValue('')
    await expect(page.locator('#sell')).toHaveValue('')
    await page.locator('#bill').fill(bill)
    await apply()
    console.log('PASS search, retry, account and global clearing')
    await page.setViewportSize({ width: 390, height: 844 })
    await noOverflow()
    await page.screenshot({ path: path.join(__dirname, 'narrow-test.png'), animations: 'disabled' })
    await open('Precision')
    await noOverflow()
    await expect(page.locator('#bill')).toHaveValue(bill)
    await close()
    const stored = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))
    assert.equal(sentinel.test(stored), false)
    await page.evaluate(() => localStorage.setItem('sub2api_locale', 'en'))
    await page.reload({ waitUntil: 'domcontentloaded' })
    await expect(card('Precision')).toContainText('Review bill')
    await open('Precision')
    await expect(page.locator('#bill')).toHaveValue('')
    await expect(button('Apply and verify')).toBeVisible()
    assert.ok(queries.length >= 6 && queries.every(q => q.method === 'GET'))
    assert.deepEqual(leaks, [])
    assert.deepEqual(errors, [])
    console.log('PASS 390px, English reload, volatile inputs, no bill in storage or requests, no page errors')
    console.log('audit GET requests:', queries.length)
  } catch (err) {
    console.error('page:', page.url(), 'errors:', errors, 'audit reads:', queries.length)
    console.error((await page.locator('body').innerText()).slice(-410))
    throw err
  } finally { await browser.close() }
}
run().catch(err => { console.error(err); process.exitCode = 1 })
