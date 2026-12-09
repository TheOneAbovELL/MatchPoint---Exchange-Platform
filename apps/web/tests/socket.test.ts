import { describe, expect, it, vi } from 'vitest'
import { MarketSocket, type SocketLike } from '../src/services/socket'

class FakeSocket implements SocketLike {
  readyState = 1
  sent: Record<string, unknown>[] = []
  closedWith: number | undefined
  onopen: SocketLike['onopen'] = null
  onmessage: SocketLike['onmessage'] = null
  onclose: SocketLike['onclose'] = null
  onerror: SocketLike['onerror'] = null
  send(data: string) {
    this.sent.push(JSON.parse(data))
  }
  close(code?: number) {
    this.closedWith = code
    this.readyState = 3
  }
  status(state: string) {
    this.onmessage?.({ data: JSON.stringify({ type: 'connection.status', payload: { state } }) })
  }
  open() {
    this.onopen?.(null)
    this.status('authenticated')
  }
  drop(code = 1006) {
    this.readyState = 3
    this.onclose?.({ code })
  }
}

function setup() {
  vi.useFakeTimers()
  const sockets: FakeSocket[] = []
  const refresh = vi.fn(async () => true)
  const market = new MarketSocket(() => {
    const socket = new FakeSocket()
    sockets.push(socket)
    return socket
  }, refresh)
  return { market, sockets, refresh }
}

describe('market socket', () => {
  it('authenticates with a message, never in the URL, then subscribes', () => {
    const { market, sockets } = setup()
    market.subscribe('orderbook', 'ALPHA')
    market.setToken('secret')
    const [socket] = sockets
    expect(socket!.sent).toEqual([])
    socket!.open()
    expect(socket!.sent).toEqual([
      { op: 'auth', token: 'secret' },
      { op: 'subscribe', channel: 'orderbook', instrument: 'ALPHA' },
    ])
    expect(market.connection).toBe('live')
  })

  it('reconnects with backoff and restores subscriptions', async () => {
    const { market, sockets } = setup()
    market.setToken('t')
    sockets[0]!.open()
    market.subscribe('trades', 'BETA')
    const seen: string[] = []
    market.onMessage((m) => seen.push(m.type))
    sockets[0]!.drop()
    expect(market.connection).toBe('reconnecting')
    expect(seen).toContain('connection.lost')
    await vi.advanceTimersByTimeAsync(600)
    expect(sockets).toHaveLength(2)
    sockets[1]!.open()
    expect(sockets[1]!.sent).toContainEqual({ op: 'subscribe', channel: 'trades', instrument: 'BETA' })
    expect(market.connection).toBe('live')
  })

  it('refreshes the session before reconnecting when authentication expired', async () => {
    const { market, sockets, refresh } = setup()
    market.setToken('old')
    sockets[0]!.open()
    sockets[0]!.drop(4001)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(refresh).toHaveBeenCalledTimes(1)
    expect(sockets).toHaveLength(2)
  })

  it('requests new snapshots when the server says to resynchronise', () => {
    const { market, sockets } = setup()
    market.setToken('t')
    sockets[0]!.open()
    market.subscribe('orderbook', 'ALPHA')
    sockets[0]!.status('engine_unavailable')
    expect(market.connection).toBe('engine_unavailable')
    sockets[0]!.status('resync')
    expect(sockets[0]!.sent.at(-1)).toEqual({ op: 'resync', instrument: 'ALPHA' })
    expect(market.connection).toBe('live')
  })

  it('unsubscribes only when the last listener leaves', () => {
    const { market, sockets } = setup()
    market.setToken('t')
    sockets[0]!.open()
    const first = market.subscribe('account')
    const second = market.subscribe('account')
    first()
    first() // releasing twice must not release the other
    expect(sockets[0]!.sent.filter((m) => m.op === 'unsubscribe')).toHaveLength(0)
    second()
    expect(sockets[0]!.sent.filter((m) => m.op === 'unsubscribe')).toHaveLength(1)
  })

  it('closes at sign-out and stays closed', async () => {
    const { market, sockets } = setup()
    market.setToken('t')
    sockets[0]!.open()
    market.setToken(null)
    expect(sockets[0]!.closedWith).toBe(1000)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sockets).toHaveLength(1)
    expect(market.connection).toBe('offline')
  })

  it('restarts a silent connection', async () => {
    const { market, sockets } = setup()
    market.setToken('t')
    sockets[0]!.open()
    await vi.advanceTimersByTimeAsync(90_000)
    expect(sockets.length).toBeGreaterThan(1)
  })
})
