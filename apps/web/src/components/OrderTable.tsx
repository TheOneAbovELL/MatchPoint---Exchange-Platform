import { useRef, useState } from 'react'
import { dateTime, humanise, money, priceOrDash, quantity, time } from '../lib/format'
import { useLoad } from '../hooks/data'
import { api, ApiError, newIdempotencyKey } from '../services/api'
import type { Order } from '../services/types'
import { Dialog, Empty, ErrorNote, SideText, Skeleton, Status } from './ui'

const open = (order: Order) => order.status === 'ACCEPTED' || order.status === 'PARTIALLY_FILLED'

/** Cancelling is shown as pending until the engine answers. */
export function useCancel(onDone: () => void) {
  const [pending, setPending] = useState<ReadonlySet<number>>(new Set())
  const [error, setError] = useState<Error>()
  const keys = useRef(new Map<number, string>())

  const cancel = async (orderId: number) => {
    setError(undefined)
    setPending((p) => new Set(p).add(orderId))
    // The same key on a retry, so an unanswered cancel is safe to repeat.
    const key = keys.current.get(orderId) ?? newIdempotencyKey()
    keys.current.set(orderId, key)
    try {
      await api.cancelOrder(orderId, key)
      keys.current.delete(orderId)
    } catch (e) {
      const failure = e instanceof ApiError ? e : new Error('The cancel could not be sent.')
      if (!(failure instanceof ApiError && failure.outcomeUnknown)) keys.current.delete(orderId)
      setError(new Error(`Order #${orderId}: ${failure.message}`))
    } finally {
      setPending((p) => {
        const next = new Set(p)
        next.delete(orderId)
        return next
      })
      onDone()
    }
  }
  return { pending, error, cancel }
}

export function OrderTable(props: {
  orders: Order[] | undefined
  loading: boolean
  error?: Error
  reload: () => void
  empty: string
  compact?: boolean
}) {
  const { orders, compact } = props
  const { pending, error: cancelError, cancel } = useCancel(props.reload)
  const [selected, setSelected] = useState<number>()

  if (!orders) return props.error ? <ErrorNote error={props.error} onRetry={props.reload} /> : <Skeleton />
  return (
    <>
      {props.error && <ErrorNote error={props.error} onRetry={props.reload} />}
      {cancelError && <ErrorNote error={cancelError} />}
      {orders.length === 0 ? (
        <Empty>{props.empty}</Empty>
      ) : (
        <table className="data-table">
          <thead>
            <tr>
              <th>Order</th>
              {!compact && <th>Time</th>}
              <th>Instrument</th>
              <th>Side</th>
              <th>Type</th>
              <th className="num">Price</th>
              <th className="num">Quantity</th>
              <th className="num">Filled</th>
              <th>Status</th>
              <th>
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {orders.map((order) => (
              <tr key={order.orderId} data-testid={`order-${order.orderId}`}>
                <td>
                  <button type="button" className="cursor-pointer font-mono text-accent underline" onClick={() => setSelected(order.orderId)}>
                    #{order.orderId}
                  </button>
                </td>
                {!compact && <td className="text-muted">{dateTime(order.createdAt)}</td>}
                <td>{order.instrument}</td>
                <td>
                  <SideText side={order.side} />
                </td>
                <td className="text-muted">
                  {humanise(order.type)} · {order.timeInForce}
                </td>
                <td className="num">
                  {order.type === 'MARKET' ? 'Market' : priceOrDash(order.limitPrice)}
                </td>
                <td className="num">{quantity(order.quantity)}</td>
                <td className="num">{quantity(order.filledQuantity)}</td>
                <td>
                  <Status status={order.status} />
                  {order.rejectReason && <span className="ml-1 text-xs text-muted">{humanise(order.rejectReason)}</span>}
                </td>
                <td className="text-right">
                  {open(order) && (
                    <button type="button" className="btn-small" disabled={pending.has(order.orderId)} aria-label={`Cancel order ${order.orderId}`} onClick={() => void cancel(order.orderId)}>
                      {pending.has(order.orderId) ? 'Cancelling…' : 'Cancel'}
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {selected !== undefined && <OrderDialog orderId={selected} onClose={() => setSelected(undefined)} />}
    </>
  )
}

function OrderDialog({ orderId, onClose }: { orderId: number; onClose: () => void }) {
  const { data, error, reload } = useLoad(`order:${orderId}`, () => api.order(orderId))
  return (
    <Dialog title={`Order #${orderId}`} onClose={onClose}>
      {error && <ErrorNote error={error} onRetry={reload} />}
      {!data && !error && <Skeleton />}
      {data && (
        <div className="space-y-4">
          <dl className="grid grid-cols-2 gap-x-4 gap-y-1">
            {(
              [
                ['Instrument', data.order.instrument],
                ['Side', <SideText key="s" side={data.order.side} />],
                ['Type', `${humanise(data.order.type)} · ${data.order.timeInForce}`],
                [data.order.type === 'MARKET' ? 'Protection price' : 'Limit price', priceOrDash(data.order.limitPrice)],
                ['Quantity', quantity(data.order.quantity)],
                ['Filled', quantity(data.order.filledQuantity)],
                ['Remaining', quantity(data.order.remainingQuantity)],
                ['Status', <Status key="st" status={data.order.status} />],
                ...(data.order.rejectReason ? [['Rejected because', humanise(data.order.rejectReason)]] : []),
                ...(data.order.closeReason ? [['Closed because', humanise(data.order.closeReason)]] : []),
                ['Placed', dateTime(data.order.createdAt)],
                ...(data.order.expiresAt ? [['Expires', dateTime(data.order.expiresAt)]] : []),
              ] as [string, React.ReactNode][]
            ).map(([label, value]) => (
              <div key={label} className="contents">
                <dt className="text-muted">{label}</dt>
                <dd>{value}</dd>
              </div>
            ))}
          </dl>
          <div>
            <h3 className="mb-1 text-xs font-semibold text-muted uppercase">Executions</h3>
            {data.fills.length === 0 ? (
              <p className="text-muted">None.</p>
            ) : (
              <table className="data-table">
                <thead>
                  <tr>
                    <th>Trade</th>
                    <th className="num">Price</th>
                    <th className="num">Quantity</th>
                  </tr>
                </thead>
                <tbody>
                  {data.fills.map((fill) => (
                    <tr key={fill.tradeId}>
                      <td className="font-mono">#{fill.tradeId}</td>
                      <td className="num">{money(fill.price)}</td>
                      <td className="num">{quantity(fill.quantity)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          {data.meta.source === 'projection' && (
            <p className="text-xs text-warn">The engine is unreachable. This is the last recorded state and may be out of date.</p>
          )}
          <p className="text-xs text-muted">Updated {time(new Date().toISOString())}</p>
        </div>
      )}
    </Dialog>
  )
}
