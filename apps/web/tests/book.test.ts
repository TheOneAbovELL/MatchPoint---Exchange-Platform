import { describe, expect, it } from 'vitest'
import { applyDelta, applySnapshot, emptyBook, ladder, type BookDelta } from '../src/services/book'
import type { BookLevel, OrderBookSnapshot } from '../src/services/types'

const level = (price: number, quantity: number): BookLevel => ({ price, quantity, orders: quantity ? 1 : 0 })
const snapshot = (bookSequence: number, bids: BookLevel[] = [], asks: BookLevel[] = []): OrderBookSnapshot => ({
  instrument: 'ALPHA', bookSequence, engineSequence: 100 + bookSequence, status: 'ACTIVE', lastPrice: 0, bids, asks,
})
const delta = (bookSequence: number, bids: BookLevel[] = [], asks: BookLevel[] = []): BookDelta => ({ bookSequence, bids, asks })

const live = () => applySnapshot(emptyBook(), snapshot(5, [level(99, 10)], [level(101, 4)])).state

describe('order book replica', () => {
  it('applies contiguous deltas and removes emptied levels', () => {
    let state = applyDelta(live(), delta(6, [level(99, 7), level(98, 3)])).state
    state = applyDelta(state, delta(7, [], [level(101, 0)])).state
    expect(state.sequence).toBe(7)
    expect([...state.bids.values()].map((l) => [l.price, l.quantity])).toEqual([[99, 7], [98, 3]])
    expect(state.asks.size).toBe(0)
  })

  it('ignores a delta the snapshot already contains', () => {
    const before = live()
    const step = applyDelta(before, delta(5, [level(99, 1)]))
    expect(step.state).toBe(before)
    expect(step.resync).toBe(false)
  })

  it('detects a gap and asks for a new snapshot', () => {
    const step = applyDelta(live(), delta(8, [level(97, 1)]))
    expect(step.resync).toBe(true)
    expect(step.state.phase).toBe('syncing')
    // The newer snapshot restores a live book.
    const restored = applySnapshot(step.state, snapshot(8, [level(97, 1)]))
    expect(restored.state.phase).toBe('live')
    expect(restored.state.sequence).toBe(8)
  })

  it('buffers deltas that arrive before the snapshot', () => {
    let state = applyDelta(emptyBook(), delta(11, [level(99, 2)])).state
    state = applyDelta(state, delta(12, [level(98, 1)])).state
    const step = applySnapshot(state, snapshot(11, [level(99, 2)]))
    expect(step.resync).toBe(false)
    expect(step.state.sequence).toBe(12)
    expect(step.state.bids.get(98)?.quantity).toBe(1)
  })

  it('resyncs again when the buffer does not connect to the snapshot', () => {
    const state = applyDelta(emptyBook(), delta(20, [level(99, 2)])).state
    const step = applySnapshot(state, snapshot(11))
    expect(step.resync).toBe(true)
    expect(step.state.phase).toBe('syncing')
  })

  it('does not go backwards for a stale snapshot', () => {
    const state = applyDelta(live(), delta(6, [level(99, 1)])).state
    expect(applySnapshot(state, snapshot(4)).state).toBe(state)
  })

  it('orders the ladder best first with running totals', () => {
    const side = new Map([[97, level(97, 5)], [99, level(99, 1)], [98, level(98, 2)]])
    expect(ladder(side, 'bids', 2).map((r) => [r.price, r.cumulative])).toEqual([[99, 1], [98, 3]])
    expect(ladder(side, 'asks', 5).map((r) => r.price)).toEqual([97, 98, 99])
  })
})
