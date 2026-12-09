// Accessibility, keyboard use, responsive layout and themes.

import AxeBuilder from '@axe-core/playwright'
import { expect, test, type Page } from '@playwright/test'
import { env, newTrader, root, type Trader } from './support'

const pages = ['/trade/ALPHA', '/markets', '/orders', '/trades', '/portfolio']
const SHOTS = `${root}docs/demonstrations/screenshots`

test.describe.configure({ mode: 'serial' })

let trader: Trader

test.beforeAll(async ({ browser }) => {
  trader = await newTrader(browser, 'Quality')
})
test.afterAll(async () => trader?.context.close())

async function settle(page: Page) {
  await expect(page.getByRole('status', { name: 'Loading' })).toHaveCount(0)
}

async function audit(page: Page, name: string) {
  const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze()
  const summary = results.violations.map((v) => `${name}: ${v.id} (${v.impact}) ${v.nodes.map((n) => n.target.join(' ')).slice(0, 4).join(' | ')}`)
  expect(summary, summary.join('\n')).toEqual([])
}

test('sign-in and registration pages have no automated accessibility violations', async ({ browser }) => {
  const context = await browser.newContext()
  const page = await context.newPage()
  for (const path of ['/login', '/register']) {
    await page.goto(path)
    await expect(page.getByRole('button', { name: /Sign in|Create account/ })).toBeVisible()
    await audit(page, path)
  }
  await page.goto('/login')
  await page.screenshot({ path: `${SHOTS}/01-sign-in.png` })
  await context.close()
})

for (const theme of ['dark', 'light'] as const) {
  test(`every trading screen passes the accessibility audit in the ${theme} theme`, async () => {
    const page = trader.page
    await page.evaluate((value) => localStorage.setItem('mp-theme', value), theme)
    for (const path of pages) {
      await page.goto(path)
      await settle(page)
      await audit(page, `${theme} ${path}`)
      const name = path.split('/')[1]
      await page.screenshot({ path: `${SHOTS}/${theme}-${name}.png`, fullPage: true })
    }
  })
}

test('an order can be placed and cancelled with the keyboard alone', async () => {
  const page = trader.page
  await page.evaluate(() => localStorage.setItem('mp-theme', 'dark'))
  await page.goto('/trade/ALPHA')
  await settle(page)
  const price = page.getByLabel('Limit price')
  await price.focus()
  await page.keyboard.type('1.00') // far below the market, so it rests
  await page.keyboard.press('Tab')
  await page.keyboard.type('1')
  await page.keyboard.press('Enter')
  const outcome = page.getByTestId('order-outcome')
  await expect(outcome).toContainText('open in the book')
  const id = /#(\d+)/.exec(await outcome.innerText())![1]
  await page.getByRole('button', { name: `Cancel order ${id}` }).focus()
  await page.keyboard.press('Enter')
  await expect(page.getByTestId(`order-${id}`)).toHaveCount(0)

  // The dialog traps focus and closes with Escape.
  await page.goto('/orders')
  await page.getByRole('button', { name: `#${id}` }).press('Enter')
  await expect(page.getByRole('dialog')).toBeVisible()
  await audit(page, 'order dialog')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)
})

for (const [label, width, height] of [['phone', 375, 812], ['tablet', 768, 1024], ['laptop', 1280, 720]] as const) {
  test(`no horizontal page scrolling on a ${label} (${width}px)`, async () => {
    const page = trader.page
    await page.setViewportSize({ width, height })
    for (const path of pages) {
      await page.goto(path)
      await settle(page)
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
      expect(overflow, `${path} overflows by ${overflow}px`).toBeLessThanOrEqual(0)
    }
    if (label === 'phone') {
      await page.goto('/trade/ALPHA')
      await settle(page)
      await page.screenshot({ path: `${SHOTS}/phone-trade.png`, fullPage: true })
    }
    await page.setViewportSize({ width: 1440, height: 900 })
  })
}

test('the system health screen is accessible and refused to traders', async ({ browser }) => {
  await trader.page.goto('/admin')
  await expect(trader.page).toHaveURL(/\/trade/)

  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } })
  const page = await context.newPage()
  await page.goto('/login')
  await page.getByLabel('Email').fill(env.ADMIN_EMAIL!)
  await page.getByLabel('Password').fill(env.ADMIN_PASSWORD!)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByTestId('engine-state')).toHaveText('READY')
  await settle(page)
  await audit(page, 'admin')
  await page.screenshot({ path: `${SHOTS}/dark-admin.png`, fullPage: true })
  await context.close()
})
