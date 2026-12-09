// Order book replica built from one snapshot plus contiguous deltas.
//
// Pure functions: given the same messages they produce the same book, whatever
// the network did. A gap in the per instrument book sequence puts the replica
// back into "syncing" until a new snapshot arrives.

import type { BookLevel, OrderBookSnapshot } from './types'

export interface BookDelta {
  bookSequence: number
  bids: BookLevel[]
  asks: BookLevel[]
}

export interface BookState {
  phase: 'syncing' | 'live'
  sequence: number
  bids: ReadonlyMap<number, BookLevel>
  asks: ReadonlyMap<number, BookLevel>
  lastPrice: number
  status: 'ACTIVE' | 'HALTED'
  /** Deltas received while waiting for a snapshot. */
  pending: BookDelta[]
}

const MAX_PENDING = 500

export const emptyBook = (): BookState => ({
  phase: 'syncing', sequence: 0, bids: new Map(), asks: new Map(), lastPrice: 0, status: 'ACTIVE', pending: [],
})

function merge(side: ReadonlyMap<number, BookLevel>, changes: BookLevel[]): ReadonlyMap<number, BookLevel> {
  if (changes.length === 0) return side
  const next = new Map(side)
  for (const level of changes) {
    if (level.quantity === 0) next.delete(level.price)
    else next.set(level.price, level)
  }
  return next
}

export interface Step {
  state: BookState
  /** The caller must request a new snapshot. */
  resync: boolean
}

export function applyDelta(state: BookState, delta: BookDelta): Step {
  if (state.phase === 'syncing') {
    return { state: { ...state, pending: [...state.pending, delta].slice(-MAX_PENDING) }, resync: false }
  }
  if (delta.bookSequence <= state.sequence) return { state, resync: false } // already included
  if (delta.bookSequence !== state.sequence + 1) {
    return { state: { ...state, phase: 'syncing', pending: [delta] }, resync: true }
  }
  return {
    state: { ...state, sequence: delta.bookSequence, bids: merge(state.bids, delta.bids), asks: merge(state.asks, delta.asks) },
    resync: false,
  }
}

export function applySnapshot(state: BookState, snapshot: OrderBookSnapshot): Step {
  // A snapshot older than what is already shown is stale; ignore it.
  if (state.phase === 'live' && snapshot.bookSequence < state.sequence) return { state, resync: false }
  let next: Step = {
    state: {
      phase: 'live',
      sequence: snapshot.bookSequence,
      bids: new Map(snapshot.bids.map((level) => [level.price, level])),
      asks: new Map(snapshot.asks.map((level) => [level.price, level])),
      lastPrice: snapshot.lastPrice,
      status: snapshot.status,
      pending: [],
    },
    resync: false,
  }
  for (const delta of [...state.pending].sort((a, b) => a.bookSequence - b.bookSequence)) {
    next = applyDelta(next.state, delta)
    if (next.resync) break
  }
  return next
}

/** Best price first, with running totals for the depth bars. */
export function ladder(side: ReadonlyMap<number, BookLevel>, direction: 'bids' | 'asks', depth: number) {
  const prices = [...side.keys()].sort((a, b) => (direction === 'bids' ? b - a : a - b)).slice(0, depth)
  let cumulative = 0
  return prices.map((price) => {
    const level = side.get(price)!
    cumulative += level.quantity
    return { ...level, cumulative }
  })
}
