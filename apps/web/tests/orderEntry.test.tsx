import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { OrderEntry } from '../src/components/OrderEntry'
import type { Instrument } from '../src/services/types'

const instrument: Instrument = {
  symbol: 'BETA', displayName: 'Beta', status: 'ACTIVE', tickSize: 5, minQuantity: 1, maxQuantity: 10_000,
  maxPrice: 10_000_000, referencePrice: 25_000, lastPrice: 0, bestBid: 0, bestAsk: 0, spread: 0, volume: 0, tradeCount: 0,
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

const filled = {
  order: { orderId: 7, status: 'FILLED', remainingQuantity: 0, quantity: 3 },
  fills: [{ tradeId: 1, price: 25_000, quantity: 3 }],
  duplicate: false,
  sequence: 9,
}

function fill(price: string, size: string) {
  fireEvent.change(screen.getByLabelText('Limit price'), { target: { value: price } })
  fireEvent.change(screen.getByLabelText('Quantity'), { target: { value: size } })
}
const submit = () => fireEvent.click(screen.getByRole('button', { name: 'Buy BETA' }))
const outcome = () => screen.getByTestId('order-outcome')

describe('order entry', () => {
  it('validates before sending', () => {
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    render(<OrderEntry instrument={instrument} account={undefined} halted={false} />)
    fill('250.00', '0')
    submit()
    expect(screen.getByRole('alert')).toHaveTextContent('whole quantity')
    fill('250.01', '1')
    submit()
    expect(screen.getByRole('alert')).toHaveTextContent('steps of 0.05')
    fill('abc', '1')
    submit()
    expect(screen.getByRole('alert')).toHaveTextContent('Enter a price')
    expect(fetch).not.toHaveBeenCalled()
  })

  it('claims nothing until the engine answers, and sends once on a double click', async () => {
    let answer!: (response: Response) => void
    const fetch = vi.fn(() => new Promise<Response>((resolve) => (answer = resolve)))
    vi.stubGlobal('fetch', fetch)
    const confirmed = vi.fn()
    render(<OrderEntry instrument={instrument} account={undefined} halted={false} onConfirmed={confirmed} />)
    fill('250', '3')
    submit()
    fireEvent.submit(screen.getByRole('button', { name: /Waiting for the engine/ }).closest('form')!)

    expect(outcome()).toHaveTextContent('Awaiting engine confirmation')
    expect(outcome()).not.toHaveTextContent(/filled/i)
    expect(fetch).toHaveBeenCalledTimes(1)
    const [, init] = fetch.mock.calls[0] as unknown as [string, RequestInit]
    expect(JSON.parse(init.body as string)).toEqual({ instrument: 'BETA', side: 'BUY', type: 'LIMIT', timeInForce: 'GTC', quantity: 3, limitPrice: 25_000 })

    answer(json(201, filled))
    await waitFor(() => expect(outcome()).toHaveTextContent('Order #7 filled: 3 at an average of 250.00.'))
    expect(confirmed).toHaveBeenCalled()
  })

  it('shows a rejection with its code', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json(422, { error: { code: 'INSUFFICIENT_FUNDS', message: 'not enough available cash' }, requestId: 'x' })))
    render(<OrderEntry instrument={instrument} account={undefined} halted={false} />)
    fill('250', '3')
    submit()
    await waitFor(() => expect(outcome()).toHaveTextContent('Rejected: not enough available cash (INSUFFICIENT_FUNDS)'))
  })

  it('retries an unknown outcome with the same idempotency key', async () => {
    const keys: string[] = []
    const fetch = vi.fn(async (_url: string, init: RequestInit) => {
      keys.push((init.headers as Record<string, string>)['Idempotency-Key']!)
      return keys.length === 1 ? json(503, { error: { code: 'ENGINE_UNAVAILABLE', message: 'no confirmation' }, requestId: 'x' }) : json(200, { ...filled, duplicate: true })
    })
    vi.stubGlobal('fetch', fetch)
    render(<OrderEntry instrument={instrument} account={undefined} halted={false} />)
    fill('250', '3')
    submit()
    await waitFor(() => expect(outcome()).toHaveTextContent('It is not known whether the order was accepted'))
    expect(outcome()).not.toHaveTextContent(/filled|rejected/i)
    fireEvent.click(screen.getByRole('button', { name: 'Retry safely' }))
    await waitFor(() => expect(outcome()).toHaveTextContent('Order #7 filled'))
    expect(keys[0]).toBeTruthy()
    expect(keys[1]).toBe(keys[0])
  })

  it('treats a lost connection as an unknown outcome', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('offline'))))
    render(<OrderEntry instrument={instrument} account={undefined} halted={false} />)
    fill('250', '3')
    submit()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Retry safely' })).toBeInTheDocument())
  })

  it('offers only immediate time in force for market orders, and no price', () => {
    render(<OrderEntry instrument={instrument} account={undefined} halted={false} />)
    fireEvent.click(screen.getByRole('button', { name: 'Market' }))
    expect(screen.queryByLabelText('Limit price')).not.toBeInTheDocument()
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['IOC', 'FOK'])
  })

  it('cannot submit while the instrument is halted', () => {
    render(<OrderEntry instrument={instrument} account={undefined} halted />)
    expect(screen.getByRole('button', { name: 'Trading halted' })).toBeDisabled()
  })
})
