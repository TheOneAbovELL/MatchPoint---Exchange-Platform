// Creates two demonstration users, builds an order book and walks through a
// partial fill, a full fill, a cancellation and a ledger check. Every step is
// verified against the API; the script fails loudly if reality disagrees.
//
//   node infrastructure/scripts/demo.mjs              full walk-through
//   node infrastructure/scripts/demo.mjs --seed-only  just populate the books
//
// Uses only simulated money. Credentials come from .env (DEMO_PASSWORD).
// Safe to run repeatedly.

import { randomUUID } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../', import.meta.url))
const env = Object.fromEntries(
  readFileSync(`${root}.env`, 'utf8')
    .split(/\r?\n/)
    .filter((line) => line && !line.startsWith('#') && line.includes('='))
    .map((line) => [line.slice(0, line.indexOf('=')), line.slice(line.indexOf('=') + 1)]),
)
const base = process.env.MP_URL ?? `http://localhost:${env.WEB_PORT || 3000}`
const seedOnly = process.argv.includes('--seed-only')

const money = (cents) => `${cents < 0 ? '-' : ''}${Math.floor(Math.abs(cents) / 100)}.${String(Math.abs(cents) % 100).padStart(2, '0')}`
const step = (text) => console.log(`\n== ${text}`)
const note = (text) => console.log(`   ${text}`)

function check(condition, message) {
  if (!condition) throw new Error(`check failed: ${message}`)
  note(`ok  ${message}`)
}

async function call(method, path, { token, body, key, allow = [] } = {}) {
  const headers = {}
  if (token) headers.Authorization = `Bearer ${token}`
  if (body) headers['Content-Type'] = 'application/json'
  if (key) headers['Idempotency-Key'] = key
  const response = await fetch(base + path, { method, headers, body: body && JSON.stringify(body) })
  const data = response.status === 204 ? null : await response.json()
  if (!response.ok && !allow.includes(response.status)) {
    throw new Error(`${method} ${path} -> ${response.status} ${JSON.stringify(data)}`)
  }
  return { status: response.status, data }
}

async function signIn(email, displayName) {
  const password = env.DEMO_PASSWORD
  const created = await call('POST', '/api/v1/auth/register', { body: { email, displayName, password }, allow: [409] })
  const session = created.status === 201 ? created.data : (await call('POST', '/api/v1/auth/login', { body: { email, password } })).data
  note(`${displayName} <${email}> ${created.status === 201 ? 'registered' : 'signed in'}`)
  return { token: session.accessToken, accountId: session.user.accountId, name: displayName }
}

const order = (user, body, allow) => call('POST', '/api/v1/orders', { token: user.token, body, key: randomUUID(), allow })
const limit = (user, instrument, side, limitPrice, quantity) => order(user, { instrument, side, type: 'LIMIT', limitPrice, quantity })
const account = async (user) => (await call('GET', `/api/v1/accounts/${user.accountId}`, { token: user.token })).data
const position = (state, instrument) => state.positions.find((p) => p.instrument === instrument)

async function clearOrders(user) {
  const { data } = await call('GET', '/api/v1/orders?status=OPEN&limit=200', { token: user.token })
  for (const open of data.items) {
    await call('POST', `/api/v1/orders/${open.orderId}/cancel`, { token: user.token, key: randomUUID(), allow: [409] })
  }
  if (data.items.length) note(`cancelled ${data.items.length} orders left from an earlier run for ${user.name}`)
}

async function main() {
  step(`Signing in the two demonstration users at ${base}`)
  const maya = await signIn('maya@demo.matchpoint.test', 'Maya (maker)')
  const tariq = await signIn('tariq@demo.matchpoint.test', 'Tariq (taker)')
  await clearOrders(maya)
  await clearOrders(tariq)

  const instruments = (await call('GET', '/api/v1/instruments', { token: maya.token })).data.items

  step('Building two sided books')
  for (const i of instruments.filter((i) => i.status === 'ACTIVE')) {
    const mid = i.referencePrice
    const gap = Math.max(i.tickSize, Math.round(mid / 1000 / i.tickSize) * i.tickSize)
    for (let level = 1; level <= 5; level++) {
      await limit(maya, i.symbol, 'BUY', mid - gap * level, 2 * level)
      await limit(maya, i.symbol, 'SELL', mid + gap * level, 2 * level)
    }
    note(`${i.symbol}: 5 bids and 5 asks around ${money(mid)}`)
  }
  if (seedOnly) return

  const alpha = instruments.find((i) => i.symbol === 'ALPHA')
  await clearOrders(maya) // start the scripted part from an empty ALPHA book

  step('Balances before trading')
  const mayaBefore = await account(maya)
  const tariqBefore = await account(tariq)
  note(`Maya  cash ${money(mayaBefore.cashAvailable)}  ALPHA ${position(mayaBefore, 'ALPHA').available}`)
  note(`Tariq cash ${money(tariqBefore.cashAvailable)}  ALPHA ${position(tariqBefore, 'ALPHA').available}`)

  const price = alpha.referencePrice
  step(`Maya offers 10 ALPHA at ${money(price)}`)
  const offer = (await limit(maya, 'ALPHA', 'SELL', price, 10)).data
  check(offer.order.status === 'ACCEPTED', `order #${offer.order.orderId} rests in the book`)
  check(position(await account(maya), 'ALPHA').reserved === 10, '10 units are reserved')

  step(`Tariq bids ${money(price + 100)} for 4: a partial fill at the resting price`)
  const lift = (await limit(tariq, 'ALPHA', 'BUY', price + 100, 4)).data
  check(lift.order.status === 'FILLED', `Tariq's order #${lift.order.orderId} is filled`)
  check(lift.fills.length === 1 && lift.fills[0].price === price, `executed at Maya's ${money(price)}, not ${money(price + 100)}`)
  const partial = (await call('GET', `/api/v1/orders/${offer.order.orderId}`, { token: maya.token })).data
  check(partial.order.status === 'PARTIALLY_FILLED' && partial.order.remainingQuantity === 6, "Maya's order is partially filled, 6 remaining")

  step('Balances after the trade')
  const mayaAfter = await account(maya)
  const tariqAfter = await account(tariq)
  check(mayaAfter.cashAvailable === mayaBefore.cashAvailable + 4 * price, `Maya received ${money(4 * price)}`)
  check(tariqAfter.cashAvailable === tariqBefore.cashAvailable - 4 * price, `Tariq paid ${money(4 * price)}; price improvement released`)
  check(position(tariqAfter, 'ALPHA').available === position(tariqBefore, 'ALPHA').available + 4, 'Tariq holds 4 more ALPHA')

  step('Repeating a request with the same idempotency key')
  const key = randomUUID()
  const body = { instrument: 'ALPHA', side: 'BUY', type: 'LIMIT', limitPrice: price, quantity: 1 }
  const first = (await call('POST', '/api/v1/orders', { token: tariq.token, body, key })).data
  const again = (await call('POST', '/api/v1/orders', { token: tariq.token, body, key })).data
  check(again.duplicate && again.order.orderId === first.order.orderId, `the retry returned order #${first.order.orderId} and traded nothing new`)

  step('Maya cancels the rest of the offer')
  const cancelled = (await call('POST', `/api/v1/orders/${offer.order.orderId}/cancel`, { token: maya.token, key: randomUUID() })).data
  check(cancelled.order.status === 'CANCELLED' && cancelled.order.filledQuantity === 5, 'cancelled with 5 filled')
  check(position(await account(maya), 'ALPHA').reserved === 0, 'the unfilled reservation is released')

  step('Ledger and trade history')
  await new Promise((resolve) => setTimeout(resolve, 500))
  const ledger = (await call('GET', `/api/v1/accounts/${maya.accountId}/ledger?limit=6`, { token: maya.token })).data
  for (const e of ledger.items) {
    note(`seq ${e.sequence} ${e.entryType.padEnd(8)} ${e.asset.padEnd(6)} ${e.bucket.padEnd(9)} ${e.asset === 'CASH' ? money(e.amount) : e.amount}`)
  }
  const trades = (await call('GET', '/api/v1/trades?limit=5', { token: tariq.token })).data
  check(trades.items.length >= 2, `Tariq's history shows ${trades.items.length} recent trades`)

  step('Rebuilding books so the screens have something to show')
  for (let level = 1; level <= 4; level++) {
    await limit(maya, 'ALPHA', 'BUY', price - 20 * level, 3 * level)
    await limit(maya, 'ALPHA', 'SELL', price + 20 * level, 3 * level)
  }

  if (env.ADMIN_EMAIL && env.ADMIN_PASSWORD) {
    step('Administrator reconciliation')
    const admin = (await call('POST', '/api/v1/auth/login', { body: { email: env.ADMIN_EMAIL, password: env.ADMIN_PASSWORD } })).data
    const report = (await call('POST', '/api/v1/admin/engine/reconcile', { token: admin.accessToken })).data
    check(report.consistent, `engine (event ${report.engineSequence}) and database (event ${report.projectionSequence}) reconcile`)
  }

  console.log(`\nDone. Open ${base} and sign in as maya@demo.matchpoint.test or tariq@demo.matchpoint.test`)
  console.log('with DEMO_PASSWORD from .env. To show recovery: .\\matchpoint.ps1 restart-engine')
}

main().catch((error) => {
  console.error(`\nDEMO FAILED: ${error.message}`)
  process.exit(1)
})
