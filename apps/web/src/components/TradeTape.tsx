import { money, quantity, time } from '../lib/format'
import type { Trade } from '../services/types'
import { Empty, ErrorNote, Panel, Skeleton } from './ui'

export function TradeTape({ trades, loading, error, reload }: { trades: Trade[]; loading: boolean; error?: Error; reload: () => void }) {
  return (
    <Panel title="Market trades">
      {error && <ErrorNote error={error} onRetry={reload} />}
      {loading && trades.length === 0 ? (
        <Skeleton />
      ) : trades.length === 0 ? (
        !error && <Empty>No trades yet.</Empty>
      ) : (
        <table className="data-table" data-testid="trade-tape">
          <thead>
            <tr>
              <th>Time</th>
              <th className="num">Price</th>
              <th className="num">Size</th>
            </tr>
          </thead>
          <tbody>
            {trades.map((trade) => (
              <tr key={trade.tradeId} className="flash">
                <td className="text-muted">{time(trade.executedAt)}</td>
                <td className={`num ${trade.aggressorSide === 'BUY' ? 'text-up' : 'text-down'}`}>
                  <span aria-hidden="true">{trade.aggressorSide === 'BUY' ? '▲ ' : '▼ '}</span>
                  <span className="sr-only">{trade.aggressorSide === 'BUY' ? 'buyer initiated' : 'seller initiated'} </span>
                  {money(trade.price)}
                </td>
                <td className="num">{quantity(trade.quantity)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Panel>
  )
}
