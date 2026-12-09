import { money, priceOrDash, quantity } from '../lib/format'
import { ladder, type BookState } from '../services/book'
import { Empty, Panel, Skeleton } from './ui'

const DEPTH = 12

type Row = ReturnType<typeof ladder>[number]

function Rows({ rows, side, max, onPick }: { rows: Row[]; side: 'bid' | 'ask'; max: number; onPick: (price: number) => void }) {
  return (
    <>
      {rows.map((row) => (
        <tr
          key={row.price}
          data-testid={`${side}-level`}
          style={{
            backgroundImage: `linear-gradient(to left, var(--${side === 'bid' ? 'up' : 'down'}-wash) ${(row.cumulative / max) * 100}%, transparent 0)`,
          }}
        >
          <td className="num">
            <button
              type="button"
              className={`cursor-pointer font-semibold ${side === 'bid' ? 'text-up' : 'text-down'}`}
              aria-label={`Use ${side} price ${money(row.price)}`}
              onClick={() => onPick(row.price)}
            >
              {money(row.price)}
            </button>
          </td>
          <td className="num">{quantity(row.quantity)}</td>
          <td className="num text-muted">{quantity(row.cumulative)}</td>
        </tr>
      ))}
    </>
  )
}

export function OrderBook({ book, onPick }: { book: BookState; onPick: (price: number) => void }) {
  const bids = ladder(book.bids, 'bids', DEPTH)
  const asks = ladder(book.asks, 'asks', DEPTH)
  const max = Math.max(1, bids.at(-1)?.cumulative ?? 0, asks.at(-1)?.cumulative ?? 0)
  const bestBid = bids[0]?.price ?? 0
  const bestAsk = asks[0]?.price ?? 0

  return (
    <Panel
      title="Order book"
      actions={
        <span className="font-mono text-xs text-muted" data-testid="book-sequence">
          {book.phase === 'live' ? `seq ${book.sequence}` : 'syncing…'}
        </span>
      }
    >
      {book.phase === 'syncing' && bids.length + asks.length === 0 ? (
        <Skeleton rows={10} />
      ) : (
        <table className={`data-table ${book.phase === 'syncing' ? 'opacity-50' : ''}`}>
          <thead>
            <tr>
              <th className="num">Price</th>
              <th className="num">Size</th>
              <th className="num">Total</th>
            </tr>
          </thead>
          <tbody aria-label="Asks">
            <Rows rows={[...asks].reverse()} side="ask" max={max} onPick={onPick} />
            {asks.length === 0 && (
              <tr>
                <td colSpan={3} className="text-center text-muted">
                  No asks
                </td>
              </tr>
            )}
          </tbody>
          <tbody>
            <tr className="bg-raised">
              <td colSpan={3} className="text-center font-mono text-xs" data-testid="spread">
                Spread {bestBid && bestAsk ? money(bestAsk - bestBid) : priceOrDash(0)}
              </td>
            </tr>
          </tbody>
          <tbody aria-label="Bids">
            <Rows rows={bids} side="bid" max={max} onPick={onPick} />
            {bids.length === 0 && (
              <tr>
                <td colSpan={3} className="text-center text-muted">
                  No bids
                </td>
              </tr>
            )}
          </tbody>
        </table>
      )}
      {book.phase === 'live' && bids.length + asks.length === 0 && <Empty>The book is empty.</Empty>}
    </Panel>
  )
}
