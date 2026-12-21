import { expect, test } from '@playwright/test'

test('classic restores Sub2API controls in both modes and leaves portal styles intact', async ({ page }) => {
  await page.goto('/e2e/harness/select.html')
  await page.addStyleTag({ url: '/src/style.css' })
  await page.locator('body').evaluate(body => {
    body.insertAdjacentHTML('beforeend', `
      <section class="bg-mesh-gradient">
        <div class="card">
          <button class="btn btn-primary">Submit</button>
          <input class="input pl-11">
          <table class="table"><thead><tr><th>Usage</th></tr></thead></table>
          <span class="stat-icon stat-icon-success"></span>
        </div>
      </section>
    `)
  })
  const root = page.locator('html')
  const card = page.locator('.card')
  const primary = page.locator('.btn-primary')
  const select = page.locator('#harness-select')
  const original = await card.evaluate(el => getComputedStyle(el).borderRadius)
  const originalButton = await primary.evaluate(el => getComputedStyle(el).backgroundImage)
  await page.addStyleTag({ url: '/src/styles/classic.css' })
  await expect(card).toHaveCSS('border-radius', original)
  await expect(primary).toHaveCSS('background-image', originalButton)

  await root.evaluate(el => el.classList.add('classic'))
  await expect(card).toHaveCSS('border-radius', '16px')
  await expect(card).toHaveCSS('box-shadow', /0px 1px 3px/)
  await expect(page.locator('body')).toHaveCSS('background-color', 'rgb(249, 250, 251)')
  await expect(page.locator('section')).toHaveCSS('background-image', /radial-gradient/)
  await expect(primary).toHaveCSS('background-image', /linear-gradient.*20, 184, 166.*13, 148, 136/)
  await expect(page.locator('.input')).toHaveCSS('border-radius', '12px')
  await expect(page.locator('.input')).toHaveCSS('padding-left', '44px')
  await expect(page.locator('th')).toHaveCSS('padding', '12px 16px')
  await expect(page.locator('.stat-icon')).toHaveCSS('color', 'rgb(5, 150, 105)')
  await select.click()
  await expect(page.getByRole('listbox')).toHaveCSS('border-radius', '12px')

  await root.evaluate(el => el.classList.add('dark'))
  await expect(page.locator('body')).toHaveCSS('background-color', 'rgb(2, 6, 23)')
  await expect(card).toHaveCSS('background-color', 'rgba(30, 41, 59, 0.5)')
  await expect(primary).toHaveCSS('color', 'rgb(255, 255, 255)')
  await expect(page.locator('.stat-icon')).toHaveCSS('color', 'rgb(52, 211, 153)')
  await expect(page.getByRole('listbox')).toHaveCSS('background-color', 'rgb(30, 41, 59)')

  await root.evaluate(el => el.classList.remove('classic', 'dark'))
  await expect(card).toHaveCSS('border-radius', original)
  await expect(primary).toHaveCSS('background-image', originalButton)
})

test('classic date controls stay inside a narrow viewport', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 })
  await page.goto('/e2e/harness/date-range.html')
  await page.addStyleTag({ url: '/src/style.css' })
  await page.addStyleTag({ url: '/src/styles/classic.css' })
  await page.locator('html').evaluate(el => el.classList.add('classic'))
  await page.locator('main').evaluate(el => el.classList.add('p-4'))
  await page.locator('.date-picker-trigger').click()
  await expect(page.locator('.date-picker-dropdown')).toBeInViewport({ ratio: 1 })
  await expect(page.locator('.date-picker-apply')).toHaveCSS('min-height', '44px')
  await expect(page.locator('.date-picker-input').first()).toHaveCSS('font-size', '16px')
})
