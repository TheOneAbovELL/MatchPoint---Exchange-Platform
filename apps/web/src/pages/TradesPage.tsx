import { useState } from 'react'
import { Dialog, Empty, ErrorNote, Panel, SideText, Skeleton } from '../components/ui'
import { useLoad, useReloadOn } from '../hooks/data'
import { usePaged } from '../hooks/pages'
import { dateTime, money, quantity, signedMoney } from '../lib/format'
import { api } from '../services/api'
import type { Trade } from '../services/types'

export function TradesPage() {
  const [instrument, setInstrument] = useState('')
  const [selected, setSelected] = useState<Trade>()
  const instruments = useLoad('instruments', api.instruments)
  const trades = usePaged(`trades:${instrument}`, (before) => api.trades({ instrument, before, limit: 50 }))
  useReloadOn(trades.refresh, (m) => m.type === 'order.updated')

  return (
    <div className="space-y-3">
      <h1 className="text-lg font-semibold">Trade history</h1>
      <label className="block text-xs text-muted">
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
      <Panel title="Your executions">
        {trades.error && <ErrorNote error={trades.error} onRetry={trades.reload} />}
        {!trades.items && !trades.error && <Skeleton />}
        {trades.items?.length === 0 && <Empty>You have not traded yet.</Empty>}
        {trades.items && trades.items.length > 0 && (
          <table className="data-table">
            <thead>
              <tr>
                <th>Trade</th>
                <th>Time</th>
                <th>Instrument</th>
                <th>Side</th>
                <th className="num">Price</th>
                <th className="num">Quantity</th>
                <th className="num">Value</th>
                <th className="num">Realised P/L</th>
                <th>Your order</th>
              </tr>
            </thead>
            <tbody>
              {trades.items.map((trade) => (
                <tr key={trade.tradeId} data-testid={`trade-${trade.tradeId}`}>
                  <td>
                    <button type="button" className="cursor-pointer font-mono text-accent underline" onClick={() => setSelected(trade)}>
                      #{trade.tradeId}
                    </button>
                  </td>
                  <td className="text-muted">{dateTime(trade.executedAt)}</td>
                  <td>{trade.instrument}</td>
                  <td>{trade.side && <SideText side={trade.side} />}</td>
                  <td className="num">{money(trade.price)}</td>
                  <td className="num">{quantity(trade.quantity)}</td>
                  <td className="num">{money(trade.price * trade.quantity)}</td>
                  <td className={`num ${(trade.realizedPnl ?? 0) > 0 ? 'text-up' : (trade.realizedPnl ?? 0) < 0 ? 'text-down' : ''}`}>
                    {trade.realizedPnl === undefined ? '—' : signedMoney(trade.realizedPnl)}
                  </td>
                  <td className="font-mono">#{trade.orderId}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Panel>
      {trades.hasMore && (
        <button type="button" className="btn" disabled={trades.loadingMore} onClick={() => void trades.more()}>
          {trades.loadingMore ? 'Loading…' : 'Load older trades'}
        </button>
      )}
      {selected && (
        <Dialog title={`Trade #${selected.tradeId}`} onClose={() => setSelected(undefined)}>
          <dl className="grid grid-cols-2 gap-x-4 gap-y-1">
            {[
              ['Instrument', selected.instrument],
              ['Executed', dateTime(selected.executedAt)],
              ['Price', money(selected.price)],
              ['Quantity', quantity(selected.quantity)],
              ['Initiated by', selected.aggressorSide === 'BUY' ? 'Buyer' : 'Seller'],
              ['Buy order', `#${selected.buyOrderId}`],
              ['Sell order', `#${selected.sellOrderId}`],
              ['Engine sequence', String(selected.sequence)],
            ].map(([label, value]) => (
              <div key={label} className="contents">
                <dt className="text-muted">{label}</dt>
                <dd>{value}</dd>
              </div>
            ))}
          </dl>
        </Dialog>
      )}
    </div>
  )
}
