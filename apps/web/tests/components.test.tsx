import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it, vi } from 'vitest'
import { ConnectionBadge } from '../src/components/Layout'
import { OrderBook } from '../src/components/OrderBook'
import { OrderTable } from '../src/components/OrderTable'
import { TradeTape } from '../src/components/TradeTape'
import { AuthPage } from '../src/pages/AuthPage'
import { Panel } from '../src/components/ui'
import { applySnapshot, emptyBook } from '../src/services/book'
import type { Order } from '../src/services/types'

const order: Order = {
  orderId: 12, accountId: 'a', instrument: 'ALPHA', side: 'SELL', type: 'LIMIT', timeInForce: 'GTC', limitPrice: 10_100,
  quantity: 5, filledQuantity: 2, remainingQuantity: 3, status: 'PARTIALLY_FILLED', sequence: 4, createdAt: '2026-01-01T10:00:00Z',
}

describe('order table', () => {
  it('shows pending while a cancel is in flight and reloads afterwards', async () => {
    let answer!: (r: Response) => void
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>((resolve) => (answer = resolve))))
    const reload = vi.fn()
    render(<OrderTable orders={[order]} loading={false} reload={reload} empty="none" />)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel order 12' }))
    expect(screen.getByRole('button', { name: 'Cancel order 12' })).toBeDisabled()
    expect(screen.getByText('Partially filled')).toBeInTheDocument() // not "Cancelled" yet
    answer(new Response(JSON.stringify({ order: { ...order, status: 'CANCELLED' }, fills: [] }), { status: 200 }))
    await waitFor(() => expect(reload).toHaveBeenCalled())
  })

  it('explains why a cancel failed', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ error: { code: 'ORDER_NOT_CANCELLABLE', message: 'the order can no longer be cancelled' } }), { status: 409 })))
    render(<OrderTable orders={[order]} loading={false} reload={() => undefined} empty="none" />)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel order 12' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Order #12: the order can no longer be cancelled')
  })

  it('has loading, empty and error states', () => {
    const { rerender } = render(<OrderTable orders={undefined} loading reload={() => undefined} empty="Nothing here." />)
    expect(screen.getByRole('status', { name: 'Loading' })).toBeInTheDocument()
    rerender(<OrderTable orders={[]} loading={false} reload={() => undefined} empty="Nothing here." />)
    expect(screen.getByText('Nothing here.')).toBeInTheDocument()
    const reload = vi.fn()
    rerender(<OrderTable orders={undefined} loading={false} error={new Error('boom')} reload={reload} empty="" />)
    fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: 'Try again' }))
    expect(reload).toHaveBeenCalled()
  })
})

describe('market display', () => {
  it('renders the ladder and lets a price be picked', () => {
    const book = applySnapshot(emptyBook(), {
      instrument: 'ALPHA', bookSequence: 3, engineSequence: 9, status: 'ACTIVE', lastPrice: 0,
      bids: [{ price: 9_900, quantity: 4, orders: 1 }], asks: [{ price: 10_100, quantity: 2, orders: 1 }],
    }).state
    const pick = vi.fn()
    render(<OrderBook book={book} onPick={pick} />)
    expect(screen.getByTestId('spread')).toHaveTextContent('Spread 2.00')
    fireEvent.click(screen.getByRole('button', { name: 'Use ask price 101.00' }))
    expect(pick).toHaveBeenCalledWith(10_100)
  })

  it('lists executions', () => {
    render(<TradeTape loading={false} reload={() => undefined} trades={[{ tradeId: 1, sequence: 1, instrument: 'ALPHA', price: 10_000, quantity: 7, aggressorSide: 'BUY', executedAt: '2026-01-01T10:00:00Z' }]} />)
    expect(screen.getByTestId('trade-tape')).toHaveTextContent('100.00')
    expect(screen.getByText('buyer initiated')).toBeInTheDocument()
  })

  it('names the connection state in text, not colour alone', () => {
    render(<ConnectionBadge state="reconnecting" />)
    expect(screen.getByRole('status')).toHaveTextContent('Reconnecting')
  })
})

describe('panel', () => {
  it('is a tab stop only while its content overflows', () => {
    const height = vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(0)
    const { rerender } = render(<Panel title="Tape">short</Panel>)
    expect(screen.queryByRole('group', { name: 'Tape, scrollable' })).not.toBeInTheDocument()
    height.mockReturnValue(500)
    rerender(<Panel title="Tape">long</Panel>)
    expect(screen.getByRole('group', { name: 'Tape, scrollable' })).toHaveAttribute('tabindex', '0')
    height.mockRestore()
  })
})

describe('sign-up form', () => {
  it('validates before calling the server', () => {
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    render(
      <MemoryRouter>
        <AuthPage mode="register" />
      </MemoryRouter>,
    )
    const submit = () => fireEvent.click(screen.getByRole('button', { name: 'Create account' }))
    submit()
    expect(screen.getByRole('alert')).toHaveTextContent('valid email')
    fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'a@example.test' } })
    submit()
    expect(screen.getByRole('alert')).toHaveTextContent('display name')
    fireEvent.change(screen.getByLabelText('Display name'), { target: { value: 'Ada' } })
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'short' } })
    submit()
    expect(screen.getByRole('alert')).toHaveTextContent('at least 10')
    expect(screen.getByLabelText('Password')).toHaveAttribute('aria-invalid', 'true')
    expect(fetch).not.toHaveBeenCalled()
  })
})
