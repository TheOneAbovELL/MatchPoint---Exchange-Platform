import { expect, type APIRequestContext, type Browser, type BrowserContext, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

export const root = fileURLToPath(new URL('../../', import.meta.url))

export const env: Record<string, string> = Object.fromEntries(
  readFileSync(`${root}.env`, 'utf8')
    .split(/\r?\n/)
    .filter((line) => line && !line.startsWith('#') && line.includes('='))
    .map((line) => [line.slice(0, line.indexOf('=')), line.slice(line.indexOf('=') + 1)]),
)

export interface Trader {
  context: BrowserContext
  page: Page
  email: string
  password: string
  /** Everything the page logged as an error. */
  errors: string[]
}

function watch(page: Page, errors: string[]) {
  page.on('pageerror', (error) => errors.push(error.message))
  page.on('console', (message) => {
    // Failed fetches are expected while a test deliberately stops the engine,
    // and the first visit has no session to refresh.
    if (message.type() === 'error' && !/Failed to load resource|WebSocket/.test(message.text())) errors.push(message.text())
  })
}

export async function newTrader(browser: Browser, name: string): Promise<Trader> {
  const context = await browser.newContext()
  const page = await context.newPage()
  const errors: string[] = []
  watch(page, errors)
  const suffix = randomBytes(5).toString('hex')
  const email = `${name.toLowerCase()}-${suffix}@e2e.matchpoint.test`
  const password = `e2e-${randomBytes(12).toString('hex')}`
  await page.goto('/register')
  await page.getByLabel('Email').fill(email)
  await page.getByLabel('Display name').fill(name)
  await page.getByLabel('Password').fill(password)
  await page.getByRole('button', { name: 'Create account' }).click()
  await expect(page.getByTestId('connection')).toHaveText('Live')
  return { context, page, email, password, errors }
}

export const cents = (text: string) => Number(text.replace(/[^0-9−-]/g, '').replace('−', '-'))

export async function readNumber(page: Page, testId: string): Promise<number> {
  const element = page.getByTestId(testId)
  await expect(element).not.toHaveText('…')
  return cents(await element.innerText())
}

export const formatPrice = (value: number) => `${Math.floor(value / 100).toLocaleString('en-US')}.${String(value % 100).padStart(2, '0')}`

export async function placeOrder(page: Page, side: 'Buy' | 'Sell', symbol: string, price: number, quantity: number) {
  await page.getByRole('group', { name: 'Side' }).getByRole('button', { name: side }).click()
  await page.getByLabel('Limit price').fill((price / 100).toFixed(2))
  await page.getByLabel('Quantity').fill(String(quantity))
  await page.getByRole('button', { name: `${side} ${symbol}` }).click()
  const outcome = page.getByTestId('order-outcome')
  await expect(outcome).toContainText(/Order #\d+|Rejected/)
  const text = await outcome.innerText()
  const id = /Order #(\d+)/.exec(text)
  return { text, orderId: id ? Number(id[1]) : 0 }
}

/**
 * A price at which a new sell becomes the best ask without crossing anything,
 * whatever earlier runs left in the book.
 */
export async function freeAskPrice(page: Page, symbol: string): Promise<number> {
  const price = await page.evaluate(
    async ([instrument]) => {
      const refreshed = await fetch('/api/v1/auth/refresh', { method: 'POST', headers: { 'X-Requested-With': 'matchpoint' } })
      const { accessToken } = await refreshed.json()
      const headers = { Authorization: `Bearer ${accessToken}` }
      const config = await (await fetch(`/api/v1/instruments/${instrument}`, { headers })).json()
      const floor = config.bestBid ? config.bestBid + config.tickSize : config.referencePrice
      const candidate = config.bestAsk ? Math.min(config.referencePrice, config.bestAsk - config.tickSize) : config.referencePrice
      const chosen = Math.max(floor, candidate)
      return !config.bestAsk || chosen < config.bestAsk ? chosen : 0
    },
    [symbol],
  )
  expect(price, `no room inside the ${symbol} spread; run .\\matchpoint.ps1 reset -Yes for a clean book`).toBeGreaterThan(0)
  return price
}

/** When the running engine process started, as the administrator sees it. */
export async function engineStartedAt(request: APIRequestContext): Promise<string> {
  const login = await request.post('/api/v1/auth/login', { data: { email: env.ADMIN_EMAIL, password: env.ADMIN_PASSWORD } })
  expect(login.ok()).toBeTruthy()
  const { accessToken } = await login.json()
  const status = await request.get('/api/v1/admin/engine/status', { headers: { Authorization: `Bearer ${accessToken}` } })
  expect(status.ok()).toBeTruthy()
  return (await status.json()).startedAt
}

/** Restarts only the matching engine, in whichever mode the stack runs. */
export function restartEngine() {
  const custom = process.env.E2E_RESTART_ENGINE
  if (custom) {
    execFileSync(custom, { shell: true, stdio: 'inherit' })
    return
  }
  execFileSync('powershell', ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', `${root}matchpoint.ps1`, 'restart-engine'], {
    stdio: 'inherit',
  })
}
