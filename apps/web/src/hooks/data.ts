import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { api } from '../services/api'
import { applyDelta, applySnapshot, emptyBook, type BookState } from '../services/book'
import type { ConnectionState, ServerMessage } from '../services/socket'
import type { Account, BookLevel, OrderBookSnapshot, Trade } from '../services/types'
import { useApp } from './context'

export interface Loaded<T> {
  data: T | undefined
  error: Error | undefined
  loading: boolean
  reload: () => void
}

/**
 * Loads data for a key, optionally re-loading on an interval. Old data stays on
 * screen while refreshing, and a response for an earlier key is dropped.
 */
export function useLoad<T>(key: string, load: () => Promise<T>, everyMs = 0): Loaded<T> {
  const [state, setState] = useState<{ key: string; data?: T; error?: Error; loading: boolean }>({ key, loading: true })
  const [version, setVersion] = useState(0)
  const loader = useRef(load)
  useEffect(() => {
    loader.current = load
  })

  useEffect(() => {
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const run = () => {
      loader.current().then(
        (data) => {
          if (cancelled) return
          setState({ key, data, loading: false })
          if (everyMs) timer = setTimeout(run, everyMs)
        },
        (error: Error) => {
          if (cancelled) return
          setState((previous) => ({ key, data: previous.key === key ? previous.data : undefined, error, loading: false }))
          if (everyMs) timer = setTimeout(run, everyMs)
        },
      )
    }
    run()
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [key, version, everyMs])

  const reload = useCallback(() => setVersion((v) => v + 1), [])
  const current = state.key === key
  return {
    data: current ? state.data : undefined,
    error: current ? state.error : undefined,
    loading: !current || state.loading,
    reload,
  }
}

export function useConnection(): ConnectionState {
  const { socket } = useApp()
  return useSyncExternalStore(
    useCallback((notify: () => void) => socket.onState(notify), [socket]),
    () => socket.connection,
  )
}

export function useMessages(handler: (message: ServerMessage) => void) {
  const { socket } = useApp()
  const latest = useRef(handler)
  useEffect(() => {
    latest.current = handler
  })
  useEffect(() => socket.onMessage((message) => latest.current(message)), [socket])
}

/** Calls reload shortly after matching messages, coalescing bursts. */
export function useReloadOn(reload: () => void, matches: (message: ServerMessage) => boolean) {
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  useMessages((message) => {
    const resynced =
      message.type === 'connection.status' &&
      ['authenticated', 'resync'].includes((message.payload as { state: string }).state)
    if ((resynced || matches(message)) && !timer.current) {
      timer.current = setTimeout(() => {
        timer.current = undefined
        reload()
      }, 150)
    }
  })
  useEffect(
    () => () => {
      clearTimeout(timer.current)
      timer.current = undefined
    },
    [],
  )
}

/** Live depth for one instrument. */
export function useBook(symbol: string): BookState {
  const { socket } = useApp()
  const [state, setState] = useState(() => ({ symbol, book: emptyBook() }))
  const book = useRef(state)

  const update = useCallback((next: BookState) => {
    book.current = { symbol: book.current.symbol, book: next }
    setState(book.current)
  }, [])

  useEffect(() => {
    book.current = { symbol, book: emptyBook() }
    setState(book.current)
    const stopListening = socket.onMessage((message) => {
      if (message.type === 'connection.lost') {
        update({ ...book.current.book, phase: 'syncing', pending: [] })
        return
      }
      if (message.instrument !== symbol) return
      if (message.type === 'orderbook.snapshot') {
        const step = applySnapshot(book.current.book, message.payload as OrderBookSnapshot)
        update(step.state)
        if (step.resync) socket.resync(symbol)
      } else if (message.type === 'orderbook.delta') {
        const payload = message.payload as { bids: BookLevel[]; asks: BookLevel[] }
        const step = applyDelta(book.current.book, { bookSequence: message.bookSequence ?? 0, ...payload })
        update(step.state)
        if (step.resync) socket.resync(symbol)
      } else if (message.type === 'market.status') {
        update({ ...book.current.book, status: (message.payload as { status: 'ACTIVE' | 'HALTED' }).status })
      }
    })
    const unsubscribe = socket.subscribe('orderbook', symbol)
    return () => {
      stopListening()
      unsubscribe()
    }
  }, [socket, symbol, update])

  return state.symbol === symbol ? state.book : emptyBook()
}

const TAPE_LENGTH = 100

/** Recent public executions: history over REST, new ones over the socket. */
export function useTape(symbol: string): { trades: Trade[]; loading: boolean; error: Error | undefined; reload: () => void } {
  const { socket } = useApp()
  const history = useLoad(`tape:${symbol}`, () => api.trades({ scope: 'market', instrument: symbol, limit: TAPE_LENGTH }))
  const [live, setLive] = useState<Trade[]>([])

  useEffect(() => {
    setLive([])
    const stop = socket.onMessage((message) => {
      if (message.type !== 'trade.executed' || message.instrument !== symbol) return
      const trade = { ...(message.payload as Trade), instrument: symbol, sequence: message.sequence }
      setLive((previous) => [trade, ...previous].slice(0, TAPE_LENGTH))
    })
    const unsubscribe = socket.subscribe('trades', symbol)
    return () => {
      stop()
      unsubscribe()
    }
  }, [socket, symbol])

  // Anything missed while disconnected is in the history.
  useReloadOn(history.reload, () => false)

  const byId = new Map<number, Trade>()
  for (const trade of [...live, ...(history.data?.items ?? [])]) {
    if (!byId.has(trade.tradeId)) byId.set(trade.tradeId, trade)
  }
  const trades = [...byId.values()].sort((a, b) => b.tradeId - a.tradeId).slice(0, TAPE_LENGTH)
  return { trades, loading: history.loading, error: history.error, reload: history.reload }
}

/** The signed-in user's authoritative balances and holdings. */
export function useAccount(): Loaded<Account> {
  const { user, socket } = useApp()
  const id = user?.accountId ?? ''
  const loaded = useLoad(`account:${id}`, () => api.account(id))
  const [pushed, setPushed] = useState<Account>()

  useEffect(() => (id ? socket.subscribe('account') : undefined), [socket, id])
  useMessages((message) => {
    if (message.type === 'account.updated' && message.accountId === id) setPushed(message.payload as Account)
  })
  useReloadOn(loaded.reload, () => false)

  // Show whichever reflects the later engine sequence.
  const newer = pushed && pushed.accountId === id && (!loaded.data || pushed.sequence >= loaded.data.sequence)
  return newer ? { ...loaded, data: pushed, error: undefined, loading: false } : loaded
}
