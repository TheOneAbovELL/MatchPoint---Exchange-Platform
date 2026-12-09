// The primary workflow, driven only through the user interface of two traders.

import { expect, test } from '@playwright/test'
import {
  engineStartedAt, env, formatPrice, freeAskPrice, newTrader, placeOrder, readNumber, restartEngine, type Trader,
} from './support'

const SYMBOL = 'GAMMA'

test.describe.configure({ mode: 'serial' })

let seller: Trader
let buyer: Trader
let price = 0
let sellOrder = 0
const tradeIds: string[] = []

test.beforeAll(async ({ browser }) => {
  seller = await newTrader(browser, 'Seller')
  buyer = await newTrader(browser, 'Buyer')
})

test.afterAll(async () => {
  await seller?.context.close()
  await buyer?.context.close()
})

test('both traders start with simulated funds and inventory', async () => {
  for (const trader of [seller, buyer]) {
    await trader.page.goto(`/trade/${SYMBOL}`)
    await expect(trader.page.getByTestId('cash-available')).toHaveText('100,000.00')
    await expect(trader.page.getByTestId('units-available')).toHaveText('500')
  }
})

test('a deposit adds simulated cash and appears in the ledger', async () => {
  const page = buyer.page
  await page.getByRole('link', { name: 'Portfolio' }).click()
  await page.getByLabel('Add simulated cash').fill('2500.00')
  await page.getByRole('button', { name: 'Deposit' }).click()
  await expect(page.getByTestId('portfolio-cash')).toHaveText('102,500.00')
  await expect(page.getByTestId('ledger')).toContainText('+2,500.00')
  await page.getByRole('link', { name: 'Trade', exact: true }).click()
  await page.getByLabel('Instrument').selectOption(SYMBOL)
})

test('a sell limit order rests and reaches the other trader live', async () => {
  price = await freeAskPrice(seller.page, SYMBOL)
  await seller.page.reload()
  await buyer.page.goto(`/trade/${SYMBOL}`)
  await expect(buyer.page.getByTestId('connection')).toHaveText('Live')

  const placed = await placeOrder(seller.page, 'Sell', SYMBOL, price, 10)
  sellOrder = placed.orderId
  expect(placed.text).toContain('open in the book')
  await expect(seller.page.getByTestId(`order-${sellOrder}`)).toContainText('Open')
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('10')

  // No reload on the buyer's side: the level arrives over the WebSocket.
  await expect(buyer.page.getByTestId('best-ask')).toHaveText(formatPrice(price))
  await expect(buyer.page.getByRole('button', { name: `Use ask price ${formatPrice(price)}` })).toBeVisible()
})

test('a matching buy executes partially at the resting price', async () => {
  const cashBefore = await readNumber(buyer.page, 'cash-available')
  const sellerCashBefore = await readNumber(seller.page, 'cash-available')

  // Bid above the ask: the execution must still use the resting price.
  const bought = await placeOrder(buyer.page, 'Buy', SYMBOL, price + 5, 4)
  expect(bought.text).toContain(`filled: 4 at an average of ${formatPrice(price)}`)

  await expect(buyer.page.getByTestId('cash-available')).toHaveText(formatPrice(cashBefore - 4 * price))
  await expect(buyer.page.getByTestId('cash-reserved')).toHaveText('0.00')
  await expect(buyer.page.getByTestId('units-available')).toHaveText('504')

  // The seller's screen updates by itself.
  await expect(seller.page.getByTestId(`order-${sellOrder}`)).toContainText('Partially filled')
  await expect(seller.page.getByTestId('cash-available')).toHaveText(formatPrice(sellerCashBefore + 4 * price))
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('6')
  await expect(seller.page.getByTestId('trade-tape')).toContainText(formatPrice(price))
  await expect(buyer.page.getByTestId('trade-tape')).toContainText(formatPrice(price))
})

test('the rest fills and both order histories agree', async () => {
  const rest = await placeOrder(buyer.page, 'Buy', SYMBOL, price, 6)
  expect(rest.text).toContain('filled: 6')
  await expect(seller.page.getByTestId(`order-${sellOrder}`)).toHaveCount(0) // no longer open
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('0')
  await expect(seller.page.getByTestId('units-available')).toHaveText('490')
  await expect(buyer.page.getByTestId('units-available')).toHaveText('510')

  await seller.page.getByRole('link', { name: 'Orders' }).click()
  await expect(seller.page.getByTestId(`order-${sellOrder}`)).toContainText('Filled')
  await seller.page.getByRole('button', { name: `#${sellOrder}` }).click()
  const dialog = seller.page.getByRole('dialog')
  await expect(dialog.getByRole('row')).toHaveCount(3) // header and two executions
  await dialog.getByRole('button', { name: 'Close' }).click()
})

test('trade history and ledger record both sides', async () => {
  await buyer.page.getByRole('link', { name: 'Trades' }).click()
  const rows = buyer.page.locator('[data-testid^="trade-"]:not([data-testid="trade-tape"])')
  await expect(rows).toHaveCount(2)
  for (const row of await rows.all()) tradeIds.push((await row.getAttribute('data-testid'))!)

  await seller.page.getByRole('link', { name: 'Trades' }).click()
  for (const id of tradeIds) await expect(seller.page.getByTestId(id)).toContainText('Sell')

  await seller.page.getByRole('link', { name: 'Portfolio' }).click()
  const ledger = seller.page.getByTestId('ledger')
  await expect(ledger).toContainText('Trade · trade #')
  await expect(ledger).toContainText('Reserve · order #')
  await expect(ledger).toContainText(`+${formatPrice(4 * price)}`)
  await expect(ledger).toContainText(`+${formatPrice(6 * price)}`)
})

test('cancelling releases the reservation', async () => {
  await seller.page.goto(`/trade/${SYMBOL}`)
  const placed = await placeOrder(seller.page, 'Sell', SYMBOL, price + 400, 7)
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('7')
  await seller.page.getByRole('button', { name: `Cancel order ${placed.orderId}` }).click()
  await expect(seller.page.getByTestId(`order-${placed.orderId}`)).toHaveCount(0)
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('0')
  await expect(seller.page.getByTestId('units-available')).toHaveText('490')
})

test('a rejected order is explained and changes nothing', async () => {
  await buyer.page.goto(`/trade/${SYMBOL}`)
  const cash = await readNumber(buyer.page, 'cash-available')
  const result = await placeOrder(buyer.page, 'Buy', SYMBOL, 9_000_000, 100)
  expect(result.text).toContain('INSUFFICIENT_FUNDS')
  await expect(buyer.page.getByTestId('cash-available')).toHaveText(formatPrice(cash))
})

test('a page reload keeps the session and the state', async () => {
  await buyer.page.reload()
  await expect(buyer.page.getByTestId('units-available')).toHaveText('510')
  await expect(buyer.page.getByTestId('connection')).toHaveText('Live')
})

test('losing the network is shown and recovered from', async () => {
  const resting = await placeOrder(seller.page, 'Sell', SYMBOL, price + 300, 3)
  const level = buyer.page.getByRole('button', { name: `Use ask price ${formatPrice(price + 300)}` })
  await expect(level).toBeVisible()
  await buyer.context.setOffline(true)
  await buyer.page.evaluate(() => window.dispatchEvent(new Event('offline')))
  // While the buyer is away the order is cancelled.
  await seller.page.getByRole('button', { name: `Cancel order ${resting.orderId}` }).click()
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('0')
  await buyer.context.setOffline(false)
  await buyer.page.reload()
  await expect(buyer.page.getByTestId('connection')).toHaveText('Live')
  await expect(level).toHaveCount(0)
})

test('an engine restart recovers the same state with no duplicate trade', async ({ request }) => {
  const open = await placeOrder(seller.page, 'Sell', SYMBOL, price + 200, 5)
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('5')
  const cash = await readNumber(buyer.page, 'cash-available')

  const startedBefore = await engineStartedAt(request)
  restartEngine()
  // Without this the test would also pass if nothing had been restarted.
  await expect.poll(() => engineStartedAt(request).catch(() => startedBefore), { timeout: 30_000 }).not.toBe(startedBefore)

  for (const trader of [seller, buyer]) await expect(trader.page.getByTestId('connection')).toHaveText('Live', { timeout: 30_000 })
  await seller.page.reload()
  await expect(seller.page.getByTestId(`order-${open.orderId}`)).toContainText('Open')
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('5')
  await buyer.page.reload()
  await expect(buyer.page.getByTestId('cash-available')).toHaveText(formatPrice(cash))
  await expect(buyer.page.getByTestId('units-available')).toHaveText('510')

  await buyer.page.getByRole('link', { name: 'Trades' }).click()
  const rows = buyer.page.locator('[data-testid^="trade-"]:not([data-testid="trade-tape"])')
  await expect(rows).toHaveCount(tradeIds.length)

  // The recovered order still trades.
  await buyer.page.goto(`/trade/${SYMBOL}`)
  const taken = await placeOrder(buyer.page, 'Buy', SYMBOL, price + 200, 5)
  expect(taken.text).toContain('filled: 5')
  await expect(seller.page.getByTestId('units-reserved')).toHaveText('0')
})

test('the administrator sees health, recovery and a clean reconciliation', async ({ browser }) => {
  const context = await browser.newContext()
  const page = await context.newPage()
  await page.goto('/login')
  await page.getByLabel('Email').fill(env.ADMIN_EMAIL!)
  await page.getByLabel('Password').fill(env.ADMIN_PASSWORD!)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('heading', { name: 'System health' })).toBeVisible()
  await expect(page.getByTestId('engine-state')).toHaveText('READY')
  await expect(page.getByTestId('recovery-result')).toHaveText('Succeeded')
  await page.getByRole('button', { name: 'Reconcile ledger' }).click()
  await expect(page.getByText('Reconciliation passed.')).toBeVisible()

  // Halting an instrument reaches a connected trader immediately.
  await buyer.page.goto(`/trade/${SYMBOL}`)
  await page.getByRole('button', { name: `Halt ${SYMBOL}` }).click()
  await expect(buyer.page.getByRole('button', { name: 'Trading halted' })).toBeDisabled()
  await page.getByRole('button', { name: `Resume ${SYMBOL}` }).click()
  await expect(buyer.page.getByRole('button', { name: `Buy ${SYMBOL}` })).toBeEnabled()
  await context.close()
})

test('signing out ends the session', async () => {
  await buyer.page.getByRole('button', { name: 'Sign out' }).click()
  await expect(buyer.page.getByRole('heading', { name: 'Sign in to MatchPoint' })).toBeVisible()
  await buyer.page.goto('/portfolio')
  await expect(buyer.page).toHaveURL(/\/login$/)
})

test('no page raised a script error', () => {
  expect([...seller.errors, ...buyer.errors]).toEqual([])
})
