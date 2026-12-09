import { useState } from 'react'
import { OrderTable } from '../components/OrderTable'
import { Panel, Tabs } from '../components/ui'
import { useLoad, useReloadOn } from '../hooks/data'
import { usePaged } from '../hooks/pages'
import { api } from '../services/api'

const filters = [
  { value: '', label: 'All' },
  { value: 'OPEN', label: 'Open' },
  { value: 'PARTIALLY_FILLED', label: 'Partially filled' },
  { value: 'FILLED', label: 'Filled' },
  { value: 'CANCELLED', label: 'Cancelled' },
  { value: 'REJECTED', label: 'Rejected' },
  { value: 'EXPIRED', label: 'Expired' },
]

export function OrdersPage() {
  const [status, setStatus] = useState('')
  const [instrument, setInstrument] = useState('')
  const [search, setSearch] = useState('')
  const instruments = useLoad('instruments', api.instruments)
  const orders = usePaged(`orders:${status}:${instrument}`, (before) => api.orders({ status, instrument, before, limit: 50 }))
  useReloadOn(orders.refresh, (m) => m.type === 'order.updated')

  const wanted = search.trim().replace(/^#/, '')
  const visible = orders.items?.filter((o) => !wanted || String(o.orderId).includes(wanted))

  return (
    <div className="space-y-3">
      <h1 className="text-lg font-semibold">Orders</h1>
      <div className="flex flex-wrap items-end gap-3">
        <Tabs label="Status" value={status} onChange={setStatus} options={filters} />
        <label className="text-xs text-muted">
          Instrument
          <select className="field mt-0.5 w-32" value={instrument} onChange={(e) => setInstrument(e.target.value)}>
            <option value="">All</option>
            {instruments.data?.items.map((i) => (
              <option key={i.symbol} value={i.symbol}>
                {i.symbol}
              </option>
            ))}
          </select>
        </label>
        <label className="text-xs text-muted">
          Find order number
          <input className="field mt-0.5 w-40" type="search" inputMode="numeric" value={search} onChange={(e) => setSearch(e.target.value)} />
        </label>
        <button type="button" className="btn ml-auto" onClick={orders.reload}>
          Refresh
        </button>
      </div>
      <Panel title={filters.find((f) => f.value === status)?.label ?? 'Orders'}>
        <OrderTable orders={visible} loading={orders.loading} error={orders.error} reload={orders.refresh} empty="No orders match." />
      </Panel>
      {orders.hasMore && (
        <button type="button" className="btn" disabled={orders.loadingMore} onClick={() => void orders.more()}>
          {orders.loadingMore ? 'Loading…' : 'Load older orders'}
        </button>
      )}
      {orders.meta && (
        <p className="text-xs text-muted">
          {orders.meta.source === 'engine' ? 'Read from the matching engine' : 'Read from order history'}, up to event {orders.meta.asOfSequence}.
        </p>
      )}
    </div>
  )
}
