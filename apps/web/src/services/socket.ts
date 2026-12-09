// One WebSocket for the whole app: authenticates, resubscribes after every
// reconnect, and backs off when the server is away. Nothing assumes that a
// message was received while disconnected.

export type ConnectionState = 'connecting' | 'live' | 'reconnecting' | 'engine_unavailable' | 'offline'

export interface ServerMessage {
  id: string
  type: string
  sequence: number
  bookSequence?: number
  timestamp: string
  schemaVersion: number
  instrument?: string
  accountId?: string
  payload: unknown
}

export type Channel = 'orderbook' | 'trades' | 'account'

type Listener = (message: ServerMessage) => void

export interface SocketLike {
  readyState: number
  send(data: string): void
  close(code?: number): void
  onopen: ((event: unknown) => void) | null
  onmessage: ((event: { data: unknown }) => void) | null
  onclose: ((event: { code: number }) => void) | null
  onerror: ((event: unknown) => void) | null
}

const OPEN = 1
const SILENCE_LIMIT_MS = 60_000
const PING_EVERY_MS = 20_000

export class MarketSocket {
  private socket: SocketLike | null = null
  private authenticated = false
  private token: string | null = null
  private attempts = 0
  private reconnectTimer: ReturnType<typeof setTimeout> | undefined
  private pingTimer: ReturnType<typeof setInterval> | undefined
  private lastHeard = 0
  private state: ConnectionState = 'offline'
  private readonly messageListeners = new Set<Listener>()
  private readonly stateListeners = new Set<(state: ConnectionState) => void>()
  /** key -> number of components that want the subscription */
  private readonly wanted = new Map<string, number>()
  private readonly create: () => SocketLike
  private readonly refresh: () => Promise<unknown>

  constructor(create: () => SocketLike, refresh: () => Promise<unknown>) {
    this.create = create
    this.refresh = refresh
  }

  get connection(): ConnectionState {
    return this.state
  }

  onMessage(listener: Listener): () => void {
    this.messageListeners.add(listener)
    return () => this.messageListeners.delete(listener)
  }

  onState(listener: (state: ConnectionState) => void): () => void {
    this.stateListeners.add(listener)
    listener(this.state)
    return () => this.stateListeners.delete(listener)
  }

  /** Called with each new access token, or null at sign-out. */
  setToken(token: string | null) {
    this.token = token
    if (!token) {
      this.stop()
    } else if (!this.socket) {
      this.connect()
    } else if (this.authenticated) {
      this.write({ op: 'auth', token }) // extend the session in place
    }
  }

  subscribe(channel: Channel, instrument = ''): () => void {
    const key = `${channel}:${instrument}`
    const count = this.wanted.get(key) ?? 0
    this.wanted.set(key, count + 1)
    if (count === 0 && this.authenticated) this.write({ op: 'subscribe', channel, instrument })
    // A second subscriber to a live book needs its own snapshot.
    if (count > 0 && channel === 'orderbook') this.resync(instrument)
    let released = false
    return () => {
      if (released) return
      released = true
      const left = (this.wanted.get(key) ?? 1) - 1
      if (left > 0) {
        this.wanted.set(key, left)
        return
      }
      this.wanted.delete(key)
      if (this.authenticated) this.write({ op: 'unsubscribe', channel, instrument })
    }
  }

  resync(instrument: string) {
    if (this.authenticated) this.write({ op: 'resync', instrument })
  }

  stop() {
    clearTimeout(this.reconnectTimer)
    clearInterval(this.pingTimer)
    const socket = this.socket
    this.socket = null
    this.authenticated = false
    if (socket) {
      socket.onclose = null
      socket.onmessage = null
      socket.close(1000)
    }
    this.setState('offline')
  }

  private setState(state: ConnectionState) {
    if (this.state === state) return
    this.state = state
    this.stateListeners.forEach((listener) => listener(state))
  }

  private write(message: object) {
    if (this.socket?.readyState === OPEN) this.socket.send(JSON.stringify(message))
  }

  private connect() {
    clearTimeout(this.reconnectTimer)
    this.setState(this.attempts === 0 ? 'connecting' : 'reconnecting')
    const socket = this.create()
    this.socket = socket
    this.lastHeard = Date.now()
    socket.onopen = () => this.write({ op: 'auth', token: this.token })
    socket.onerror = () => undefined // a close always follows
    socket.onmessage = (event) => this.receive(String(event.data))
    socket.onclose = (event) => this.closed(event.code)

    clearInterval(this.pingTimer)
    this.pingTimer = setInterval(() => {
      // A dead network does not always close the socket.
      if (Date.now() - this.lastHeard > SILENCE_LIMIT_MS) this.restart()
      else if (this.authenticated) this.write({ op: 'ping' })
    }, PING_EVERY_MS)
  }

  private restart() {
    const socket = this.socket
    if (!socket) return
    socket.onclose = null
    socket.onmessage = null
    socket.close(4000)
    this.closed(4000)
  }

  private closed(code: number) {
    clearInterval(this.pingTimer)
    this.socket = null
    this.authenticated = false
    if (!this.token) {
      this.setState('offline')
      return
    }
    this.setState('reconnecting')
    this.emit({ id: '', type: 'connection.lost', sequence: 0, timestamp: '', schemaVersion: 1, payload: null })
    const delay = Math.min(10_000, 500 * 2 ** this.attempts) * (0.5 + Math.random() / 2)
    this.attempts += 1
    this.reconnectTimer = setTimeout(() => {
      if (code === 4001) {
        // The token expired or was revoked: get a new one first.
        void this.refresh().then(() => this.token && !this.socket && this.connect())
      } else {
        this.connect()
      }
    }, delay)
  }

  private emit(message: ServerMessage) {
    this.messageListeners.forEach((listener) => listener(message))
  }

  private receive(data: string) {
    this.lastHeard = Date.now()
    let message: ServerMessage
    try {
      message = JSON.parse(data) as ServerMessage
    } catch {
      return
    }
    if (message.type === 'connection.status') {
      const { state } = message.payload as { state: string }
      if (state === 'authenticated' && !this.authenticated) {
        this.authenticated = true
        this.attempts = 0
        this.setState('live')
        for (const key of this.wanted.keys()) {
          const [channel, instrument] = key.split(':') as [Channel, string]
          this.write({ op: 'subscribe', channel, instrument })
        }
      } else if (state === 'engine_unavailable') {
        this.setState('engine_unavailable')
      } else if (state === 'resync') {
        this.setState('live')
        for (const key of this.wanted.keys()) {
          const [channel, instrument] = key.split(':') as [Channel, string]
          if (channel === 'orderbook') this.resync(instrument)
        }
      }
    }
    this.emit(message)
  }
}
