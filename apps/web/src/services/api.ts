// Typed API client. The access token lives only in memory; the refresh token is
// an HttpOnly cookie that scripts cannot read.

import type {
  Account, CommandResponse, EngineMetrics, EngineStatus, Instrument, LedgerEntry, List, Meta, NewOrder,
  Order, OrderBookSnapshot, OrderDetail, PerformancePoint, Position, Profile, Reconciliation, Recovery,
  Session, Trade,
} from './types'

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly details: unknown
  constructor(status: number, code: string, message: string, details?: unknown) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.details = details
  }
  /** The server may or may not have acted; only a retry with the same key can tell. */
  get outcomeUnknown(): boolean {
    return this.code === 'ENGINE_UNAVAILABLE' || this.code === 'NETWORK_ERROR' || this.code === 'BAD_GATEWAY'
  }
}

type SessionListener = (session: Session | null) => void

let session: Session | null = null
let refreshTimer: ReturnType<typeof setTimeout> | undefined
let inflight: Promise<boolean> | null = null
const listeners = new Set<SessionListener>()

export function onSessionChange(listener: SessionListener): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

export const currentSession = () => session

function setSession(next: Session | null) {
  session = next
  clearTimeout(refreshTimer)
  if (next) {
    const lifetime = Date.parse(next.accessTokenExpiresAt) - Date.now()
    refreshTimer = setTimeout(() => void refreshSession(), Math.max(5_000, lifetime - 60_000))
  }
  listeners.forEach((listener) => listener(next))
}

async function send(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(path, init)
  } catch {
    throw new ApiError(0, 'NETWORK_ERROR', 'The server could not be reached.')
  }
}

async function toError(response: Response): Promise<ApiError> {
  try {
    const body = await response.json()
    return new ApiError(response.status, body.error.code, body.error.message, body.error.details)
  } catch {
    const code = response.status >= 502 && response.status <= 504 ? 'BAD_GATEWAY' : 'UNEXPECTED_RESPONSE'
    return new ApiError(response.status, code, `The server answered ${response.status}.`)
  }
}

const cookieHeaders = { 'X-Requested-With': 'matchpoint' }

/** Rotates the refresh cookie. Resolves false when the user must sign in. */
export function refreshSession(): Promise<boolean> {
  if (inflight) return inflight
  const run = async () => {
    const response = await send('/api/v1/auth/refresh', { method: 'POST', headers: cookieHeaders })
    if (response.ok) {
      setSession((await response.json()) as Session)
      return true
    }
    if (response.status === 401 || response.status === 403) setSession(null)
    return false
  }
  // Tabs share the cookie, so they must take turns rotating it.
  const locked: Promise<boolean> = navigator.locks
    ? navigator.locks.request('matchpoint-refresh', run).then(Boolean)
    : run()
  inflight = locked.catch(() => false).finally(() => (inflight = null))
  return inflight
}

interface Options {
  method?: 'GET' | 'POST'
  body?: unknown
  idempotencyKey?: string
}

async function request<T>(path: string, options: Options = {}, retried = false): Promise<T> {
  const headers: Record<string, string> = {}
  if (session) headers.Authorization = `Bearer ${session.accessToken}`
  if (options.body !== undefined) headers['Content-Type'] = 'application/json'
  if (options.idempotencyKey) headers['Idempotency-Key'] = options.idempotencyKey
  const response = await send(path, {
    method: options.method ?? 'GET',
    headers,
    body: options.body === undefined ? undefined : JSON.stringify(options.body),
  })
  // An expired token is rejected before the request does anything, so it is
  // safe to refresh and send it again.
  if (response.status === 401 && !retried && session && (await refreshSession())) {
    return request<T>(path, options, true)
  }
  if (response.status === 401 && session) setSession(null)
  if (!response.ok) throw await toError(response)
  return response.status === 204 ? (undefined as T) : ((await response.json()) as T)
}

function query(params: Record<string, string | number | undefined>): string {
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== '') search.set(key, String(value))
  }
  const text = search.toString()
  return text ? `?${text}` : ''
}

export const newIdempotencyKey = () =>
  crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}-${Math.random().toString(16).slice(2)}`

async function authenticate(path: string, body: unknown): Promise<Profile> {
  const response = await send(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!response.ok) throw await toError(response)
  const next = (await response.json()) as Session
  setSession(next)
  return next.user
}

export const api = {
  login: (email: string, password: string) => authenticate('/api/v1/auth/login', { email, password }),
  register: (email: string, displayName: string, password: string) =>
    authenticate('/api/v1/auth/register', { email, displayName, password }),
  async logout() {
    const headers: Record<string, string> = { ...cookieHeaders }
    if (session) headers.Authorization = `Bearer ${session.accessToken}`
    await send('/api/v1/auth/logout', { method: 'POST', headers }).catch(() => undefined)
    setSession(null)
  },

  instruments: () => request<{ items: Instrument[]; meta: Meta }>('/api/v1/instruments'),
  orderBook: (symbol: string) => request<OrderBookSnapshot>(`/api/v1/instruments/${encodeURIComponent(symbol)}/orderbook`),

  account: (id: string) => request<Account>(`/api/v1/accounts/${id}`),
  positions: (id: string) => request<{ items: Position[]; meta: Meta }>(`/api/v1/accounts/${id}/positions`),
  ledger: (id: string, before?: string) => request<List<LedgerEntry>>(`/api/v1/accounts/${id}/ledger${query({ before, limit: 25 })}`),
  deposit: (id: string, amount: number, idempotencyKey: string) =>
    request<{ account: Account; duplicate: boolean }>(`/api/v1/accounts/${id}/deposits`, { method: 'POST', body: { amount }, idempotencyKey }),

  submitOrder: (order: NewOrder, idempotencyKey: string) =>
    request<CommandResponse>('/api/v1/orders', { method: 'POST', body: order, idempotencyKey }),
  cancelOrder: (orderId: number, idempotencyKey: string) =>
    request<CommandResponse>(`/api/v1/orders/${orderId}/cancel`, { method: 'POST', idempotencyKey }),
  orders: (params: { status?: string; instrument?: string; before?: string; limit?: number }) =>
    request<List<Order>>(`/api/v1/orders${query(params)}`),
  order: (id: number) => request<OrderDetail>(`/api/v1/orders/${id}`),

  trades: (params: { scope?: 'mine' | 'market'; instrument?: string; before?: string; limit?: number }) =>
    request<List<Trade>>(`/api/v1/trades${query(params)}`),
  performance: () => request<{ items: PerformancePoint[]; meta: Meta }>('/api/v1/portfolio/performance'),

  engineStatus: () => request<EngineStatus>('/api/v1/admin/engine/status'),
  engineMetrics: () => request<EngineMetrics>('/api/v1/admin/engine/metrics'),
  engineRecovery: () => request<Recovery>('/api/v1/admin/engine/recovery'),
  reconcile: () => request<Reconciliation>('/api/v1/admin/engine/reconcile', { method: 'POST' }),
  snapshot: () => request<{ sequence: number }>('/api/v1/admin/engine/snapshot', { method: 'POST' }),
  setInstrumentStatus: (symbol: string, status: 'ACTIVE' | 'HALTED') =>
    request<{ symbol: string; status: string }>(`/api/v1/admin/instruments/${symbol}/status`, { method: 'POST', body: { status } }),
}
