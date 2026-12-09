// Order ticket. Nothing here is ever shown as executed until the engine has
// answered: the only source of "filled" is the response body.

import { useEffect, useRef, useState, type FormEvent } from 'react'
import { money, parsePrice, parseQuantity, quantity as formatQuantity } from '../lib/format'
import { api, ApiError, newIdempotencyKey } from '../services/api'
import type { Account, CommandResponse, Instrument, NewOrder, OrderType, Side, TimeInForce } from '../services/types'
import { Panel, Tabs } from './ui'

type Outcome =
  | { kind: 'idle' }
  | { kind: 'sending' }
  | { kind: 'confirmed'; text: string; tone: 'up' | 'warn' }
  | { kind: 'failed'; text: string }
  | { kind: 'unknown'; text: string; order: NewOrder; key: string }

export function describe({ order, fills }: CommandResponse): { text: string; tone: 'up' | 'warn' } {
  const filled = fills.reduce((sum, f) => sum + f.quantity, 0)
  const value = fills.reduce((sum, f) => sum + f.quantity * f.price, 0)
  const average = filled ? ` at an average of ${money(Math.round(value / filled))}` : ''
  const id = `Order #${order.orderId}`
  switch (order.status) {
    case 'FILLED':
      return { text: `${id} filled: ${formatQuantity(filled)}${average}.`, tone: 'up' }
    case 'PARTIALLY_FILLED':
      return { text: `${id} partially filled: ${formatQuantity(filled)}${average}, ${formatQuantity(order.remainingQuantity)} still open.`, tone: 'up' }
    case 'ACCEPTED':
      return { text: `${id} is open in the book: ${formatQuantity(order.remainingQuantity)} waiting.`, tone: 'up' }
    default: {
      const why: Record<string, string> = {
        IOC_REMAINDER: 'immediate-or-cancel remainder',
        MARKET_REMAINDER: 'no more liquidity within price protection',
        SELF_TRADE_PREVENTION: 'it would have traded with your own order',
      }
      const reason = why[order.closeReason ?? ''] ?? order.status.toLowerCase()
      return { text: `${id} ${order.status.toLowerCase()} (${reason}). Filled ${formatQuantity(filled)}${average}.`, tone: 'warn' }
    }
  }
}

export function OrderEntry(props: {
  instrument: Instrument
  account: Account | undefined
  halted: boolean
  /** A price clicked in the book. The counter makes repeat clicks count. */
  picked?: { price: number; at: number }
  onConfirmed?: () => void
}) {
  const { instrument, account } = props
  const [side, setSide] = useState<Side>('BUY')
  const [type, setType] = useState<OrderType>('LIMIT')
  const [tif, setTif] = useState<TimeInForce>('GTC')
  const [price, setPrice] = useState('')
  const [size, setSize] = useState('')
  const [minutes, setMinutes] = useState('60')
  const [problem, setProblem] = useState<{ field: 'price' | 'size' | 'minutes'; text: string }>()
  const [outcome, setOutcome] = useState<Outcome>({ kind: 'idle' })
  const sending = useRef(false)

  useEffect(() => {
    setPrice('')
    setProblem(undefined)
    setOutcome({ kind: 'idle' })
  }, [instrument.symbol])

  useEffect(() => {
    if (props.picked) {
      setType('LIMIT')
      setPrice((props.picked.price / 100).toFixed(2))
    }
  }, [props.picked])

  const chooseType = (next: OrderType) => {
    setType(next)
    setTif(next === 'MARKET' ? 'IOC' : 'GTC')
    setProblem(undefined)
  }

  const send = async (order: NewOrder, key: string) => {
    if (sending.current) return // a double click is one order
    sending.current = true
    setOutcome({ kind: 'sending' })
    try {
      const response = await api.submitOrder(order, key)
      setOutcome({ kind: 'confirmed', ...describe(response) })
      setSize('')
      props.onConfirmed?.()
    } catch (error) {
      if (error instanceof ApiError && error.outcomeUnknown) {
        setOutcome({ kind: 'unknown', text: error.message, order, key })
      } else {
        const message = error instanceof ApiError ? `${error.message} (${error.code})` : 'The order could not be sent.'
        setOutcome({ kind: 'failed', text: `Rejected: ${message}` })
        props.onConfirmed?.()
      }
    } finally {
      sending.current = false
    }
  }

  const submit = (event: FormEvent) => {
    event.preventDefault()
    setProblem(undefined)
    const units = parseQuantity(size)
    if (units === null || units < instrument.minQuantity || units > instrument.maxQuantity) {
      setProblem({
        field: 'size',
        text: `Enter a whole quantity from ${instrument.minQuantity} to ${formatQuantity(instrument.maxQuantity)}.`,
      })
      return
    }
    const order: NewOrder = { instrument: instrument.symbol, side, type, timeInForce: tif, quantity: units }
    if (type === 'LIMIT') {
      const cents = parsePrice(price)
      if (cents === null || cents > instrument.maxPrice) {
        setProblem({ field: 'price', text: 'Enter a price such as 101.25.' })
        return
      }
      if (cents % instrument.tickSize !== 0) {
        setProblem({ field: 'price', text: `Prices move in steps of ${money(instrument.tickSize)}.` })
        return
      }
      order.limitPrice = cents
    }
    if (tif === 'GTD') {
      const after = parseQuantity(minutes)
      if (after === null) {
        setProblem({ field: 'minutes', text: 'Enter the lifetime in whole minutes.' })
        return
      }
      order.expiresAt = new Date(Date.now() + after * 60_000).toISOString()
    }
    void send(order, newIdempotencyKey())
  }

  const position = account?.positions.find((p) => p.instrument === instrument.symbol)
  const units = parseQuantity(size)
  const cents = parsePrice(price)
  const estimate = type === 'LIMIT' && units && cents ? units * cents : null
  const errorId = 'order-entry-error'
  const describedBy = (field: string) => (problem?.field === field ? { 'aria-invalid': true, 'aria-describedby': errorId } : {})

  return (
    <Panel title="Order entry">
      <form className="space-y-3 p-3" onSubmit={submit} noValidate>
        <div role="group" aria-label="Side" className="grid grid-cols-2 gap-1">
          {(['BUY', 'SELL'] as const).map((value) => (
            <button
              key={value}
              type="button"
              aria-pressed={side === value}
              onClick={() => setSide(value)}
              className={`btn ${side === value ? (value === 'BUY' ? 'border-up bg-up-wash text-up' : 'border-down bg-down-wash text-down') : 'text-muted'}`}
            >
              {value === 'BUY' ? 'Buy' : 'Sell'}
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Tabs label="Order type" value={type} onChange={chooseType} options={[{ value: 'LIMIT', label: 'Limit' }, { value: 'MARKET', label: 'Market' }]} />
          <label className="flex items-center gap-1 text-xs text-muted">
            Time in force
            <select className="field w-auto py-0.5" value={tif} onChange={(e) => setTif(e.target.value as TimeInForce)}>
              {type === 'LIMIT' && <option value="GTC">GTC</option>}
              <option value="IOC">IOC</option>
              <option value="FOK">FOK</option>
              {type === 'LIMIT' && <option value="GTD">GTD</option>}
            </select>
          </label>
        </div>
        {type === 'LIMIT' ? (
          <div>
            <label className="label" htmlFor="price">
              Limit price
            </label>
            <input id="price" className="field num" inputMode="decimal" autoComplete="off" value={price} onChange={(e) => setPrice(e.target.value)} placeholder="0.00" {...describedBy('price')} />
          </div>
        ) : (
          <p className="rounded bg-raised px-2 py-1.5 text-xs text-muted">
            Trades now, at most 5% beyond the best price. Anything unfilled is cancelled.
          </p>
        )}
        <div>
          <label className="label" htmlFor="quantity">
            Quantity
          </label>
          <input id="quantity" className="field num" inputMode="numeric" autoComplete="off" value={size} onChange={(e) => setSize(e.target.value)} placeholder="0" {...describedBy('size')} />
        </div>
        {tif === 'GTD' && (
          <div>
            <label className="label" htmlFor="minutes">
              Expires after (minutes)
            </label>
            <input id="minutes" className="field num" inputMode="numeric" value={minutes} onChange={(e) => setMinutes(e.target.value)} {...describedBy('minutes')} />
          </div>
        )}
        {problem && (
          <p id={errorId} role="alert" className="text-xs text-down">
            {problem.text}
          </p>
        )}
        <dl className="space-y-0.5 text-xs text-muted">
          <div className="flex justify-between">
            <dt>{side === 'BUY' ? 'Available cash' : `Available ${instrument.symbol}`}</dt>
            <dd className="font-mono tabular-nums">
              {account ? (side === 'BUY' ? money(account.cashAvailable) : formatQuantity(position?.available ?? 0)) : '…'}
            </dd>
          </div>
          {estimate !== null && (
            <div className="flex justify-between">
              <dt>{side === 'BUY' ? 'Maximum cost' : 'Minimum proceeds'}</dt>
              <dd className="font-mono tabular-nums">{money(estimate)}</dd>
            </div>
          )}
        </dl>
        <button type="submit" className="btn-primary w-full" disabled={outcome.kind === 'sending' || props.halted}>
          {props.halted ? 'Trading halted' : outcome.kind === 'sending' ? 'Waiting for the engine…' : `${side === 'BUY' ? 'Buy' : 'Sell'} ${instrument.symbol}`}
        </button>
        <div role="status" aria-live="polite" data-testid="order-outcome" className="min-h-10 text-xs">
          {outcome.kind === 'sending' && <p className="text-muted">Awaiting engine confirmation…</p>}
          {outcome.kind === 'confirmed' && <p className={outcome.tone === 'up' ? 'text-up' : 'text-warn'}>{outcome.text}</p>}
          {outcome.kind === 'failed' && <p className="text-down">{outcome.text}</p>}
          {outcome.kind === 'unknown' && (
            <div className="space-y-1 text-warn">
              <p>{outcome.text} It is not known whether the order was accepted.</p>
              <button type="button" className="btn-small" onClick={() => void send(outcome.order, outcome.key)}>
                Retry safely
              </button>
              <p className="text-muted">Retrying cannot create a second order.</p>
            </div>
          )}
        </div>
      </form>
    </Panel>
  )
}
