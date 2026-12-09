// Mirrors of the API's JSON. Prices and cash are integer cents.

export type Side = 'BUY' | 'SELL'
export type OrderType = 'LIMIT' | 'MARKET'
export type TimeInForce = 'GTC' | 'IOC' | 'FOK' | 'GTD'
export type OrderStatus = 'ACCEPTED' | 'PARTIALLY_FILLED' | 'FILLED' | 'CANCELLED' | 'REJECTED' | 'EXPIRED'

export interface Profile {
  id: string
  email: string
  displayName: string
  role: 'user' | 'admin'
  status: 'active' | 'disabled'
  accountId?: string
  createdAt: string
}

export interface Session {
  user: Profile
  accessToken: string
  accessTokenExpiresAt: string
}

export interface Meta {
  source: 'engine' | 'projection'
  asOfSequence: number
}

export interface List<T> {
  items: T[]
  nextCursor?: string
  meta: Meta
}

export interface Instrument {
  symbol: string
  displayName: string
  status: 'ACTIVE' | 'HALTED'
  tickSize: number
  minQuantity: number
  maxQuantity: number
  maxPrice: number
  referencePrice: number
  lastPrice: number
  bestBid: number
  bestAsk: number
  spread: number
  volume: number
  tradeCount: number
}

export interface BookLevel {
  price: number
  quantity: number
  orders: number
}

export interface OrderBookSnapshot {
  instrument: string
  bookSequence: number
  engineSequence: number
  status: 'ACTIVE' | 'HALTED'
  lastPrice: number
  bids: BookLevel[]
  asks: BookLevel[]
}

export interface Order {
  orderId: number
  accountId: string
  instrument: string
  clientOrderId?: string
  side: Side
  type: OrderType
  timeInForce: TimeInForce
  limitPrice: number
  quantity: number
  filledQuantity: number
  remainingQuantity: number
  status: OrderStatus
  rejectReason?: string
  closeReason?: string
  sequence: number
  createdAt: string
  expiresAt?: string
}

export interface Fill {
  tradeId: number
  price: number
  quantity: number
}

export interface CommandResponse {
  order: Order
  fills: Fill[]
  duplicate: boolean
  sequence: number
}

export interface OrderDetail {
  order: Order
  fills: Fill[]
  meta: Meta
}

export interface NewOrder {
  instrument: string
  side: Side
  type: OrderType
  timeInForce?: TimeInForce
  limitPrice?: number
  quantity: number
  expiresAt?: string
}

export interface Trade {
  tradeId: number
  sequence: number
  instrument: string
  price: number
  quantity: number
  aggressorSide: Side
  executedAt: string
  side?: Side
  orderId?: number
  buyOrderId?: number
  sellOrderId?: number
  realizedPnl?: number
}

export interface Position {
  instrument: string
  available: number
  reserved: number
  quantity: number
  averagePrice: number
  costBasis: number
  markPrice: number
  marketValue: number
  unrealizedPnl: number
  realizedPnl: number
}

export interface Account {
  accountId: string
  currency: string
  cashAvailable: number
  cashReserved: number
  cashTotal: number
  marketValue: number
  totalValue: number
  realizedPnl: number
  unrealizedPnl: number
  positions: Position[]
  sequence: number
}

export interface LedgerEntry {
  sequence: number
  leg: number
  asset: string
  bucket: 'AVAILABLE' | 'RESERVED'
  amount: number
  entryType: string
  orderId?: number
  tradeId?: number
  createdAt: string
}

export interface PerformancePoint {
  tradeId: number
  executedAt: string
  instrument: string
  realized: number
  cumulative: number
}

export interface EngineStatus {
  state: 'READY' | 'RECOVERY_FAILED' | 'PERSISTENCE_FAILED'
  failure?: string
  engineId: string
  startedAt: string
  uptimeSeconds: number
  sequence: number
  snapshotSequence: number
  durability: string
  walBytes: number
  openOrders: number
  accounts: number
  projection: { lastSequence: number; error?: string; updatedAt: string }
  projectionLag: number
  databaseUp: boolean
  redisUp: boolean
  wsConnections: number
  apiUptimeSeconds: number
}

export interface Latency {
  count: number
  p50Micros: number
  p95Micros: number
  p99Micros: number
  maxMicros: number
}

export interface EngineMetrics {
  ordersReceived: number
  ordersAccepted: number
  ordersRejected: number
  tradesExecuted: number
  ordersClosed: number
  duplicateCommands: number
  ordersPerSecond: number
  tradesPerSecond: number
  commandLatency: Latency
  matchingLatency: Latency
  syncLatency: Latency
  httpRequests: number
  httpServerErrors: number
  errorRate: number
  wsConnections: number
  wsMessagesSent: number
  wsSlowConsumers: number
}

export interface Recovery {
  succeeded: boolean
  durationMicros: number
  snapshotSequence: number
  replayedEvents: number
  truncatedBytes: number
  warnings: string[]
  failure?: string
  completedAt: string
}

export interface Reconciliation {
  consistent: boolean
  engineSequence: number
  projectionSequence: number
  engineViolations: string[]
  databaseViolations: string[]
}
