import { Link } from 'react-router-dom'
import { ErrorNote, Panel, Skeleton, Empty } from '../components/ui'
import { useLoad } from '../hooks/data'
import { money, priceOrDash, quantity, signedMoney, time } from '../lib/format'
import { api } from '../services/api'

const REFRESH_MS = 2_000

export function MarketsPage() {
  const instruments = useLoad('instruments', api.instruments, REFRESH_MS)
  const symbols = instruments.data?.items.map((i) => i.symbol) ?? []
  const activity = useLoad(
    `activity:${symbols.join(',')}`,
    async () => {
      const lists = await Promise.all(symbols.map((s) => api.trades({ scope: 'market', instrument: s, limit: 10 })))
      return lists.flatMap((l) => l.items).sort((a, b) => b.tradeId - a.tradeId).slice(0, 20)
    },
    REFRESH_MS,
  )

  return (
    <div className="space-y-3">
      <h1 className="text-lg font-semibold">Market overview</h1>
      <Panel title="Instruments">
        {instruments.error && <ErrorNote error={instruments.error} onRetry={instruments.reload} />}
        {!instruments.data && !instruments.error && <Skeleton />}
        {instruments.data && (
          <table className="data-table">
            <thead>
              <tr>
                <th>Symbol</th>
                <th>Name</th>
                <th>Session</th>
                <th className="num">Last</th>
                <th className="num">vs reference</th>
                <th className="num">Bid</th>
                <th className="num">Ask</th>
                <th className="num">Spread</th>
                <th className="num">Volume</th>
                <th className="num">Trades</th>
              </tr>
            </thead>
            <tbody>
              {instruments.data.items.map((i) => {
                const change = i.lastPrice ? i.lastPrice - i.referencePrice : 0
                return (
                  <tr key={i.symbol}>
                    <td>
                      <Link className="font-semibold text-accent underline" to={`/trade/${i.symbol}`}>
                        {i.symbol}
                      </Link>
                    </td>
                    <td className="text-muted">{i.displayName}</td>
                    <td className={i.status === 'HALTED' ? 'text-down' : ''}>{i.status === 'HALTED' ? 'Halted' : 'Open'}</td>
                    <td className="num">{priceOrDash(i.lastPrice)}</td>
                    <td className={`num ${change > 0 ? 'text-up' : change < 0 ? 'text-down' : ''}`}>{i.lastPrice ? signedMoney(change) : '—'}</td>
                    <td className="num">{priceOrDash(i.bestBid)}</td>
                    <td className="num">{priceOrDash(i.bestAsk)}</td>
                    <td className="num">{i.bestBid && i.bestAsk ? money(i.spread) : '—'}</td>
                    <td className="num">{quantity(i.volume)}</td>
                    <td className="num">{quantity(i.tradeCount)}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </Panel>
      <Panel title="Recent activity">
        {activity.error && <ErrorNote error={activity.error} onRetry={activity.reload} />}
        {activity.data?.length === 0 && <Empty>No trades yet.</Empty>}
        {!activity.data && !activity.error && <Skeleton />}
        {activity.data && activity.data.length > 0 && (
          <table className="data-table">
            <thead>
              <tr>
                <th>Time</th>
                <th>Instrument</th>
                <th className="num">Price</th>
                <th className="num">Quantity</th>
              </tr>
            </thead>
            <tbody>
              {activity.data.map((t) => (
                <tr key={t.tradeId}>
                  <td className="text-muted">{time(t.executedAt)}</td>
                  <td>{t.instrument}</td>
                  <td className="num">{money(t.price)}</td>
                  <td className="num">{quantity(t.quantity)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Panel>
    </div>
  )
}
