import { useState } from 'react'
import { Navigate, useNavigate, useParams } from 'react-router-dom'
import { LineChart } from '../components/LineChart'
import { OrderBook } from '../components/OrderBook'
import { OrderEntry } from '../components/OrderEntry'
import { OrderTable } from '../components/OrderTable'
import { TradeTape } from '../components/TradeTape'
import { ErrorNote, Panel, Skeleton, Stat } from '../components/ui'
import { useAccount, useBook, useLoad, useReloadOn, useTape } from '../hooks/data'
import { money, priceOrDash, quantity, signedMoney } from '../lib/format'
import { api } from '../services/api'
import type { Instrument } from '../services/types'

export function TerminalPage() {
  const { symbol } = useParams()
  const instruments = useLoad('instruments', api.instruments, 5_000)
  if (!instruments.data) {
    return instruments.error ? <ErrorNote error={instruments.error} onRetry={instruments.reload} /> : <Skeleton rows={8} />
  }
  const all = instruments.data.items
  const instrument = all.find((i) => i.symbol === symbol)
  if (!instrument) return <Navigate to={`/trade/${all[0]?.symbol ?? ''}`} replace />
  return <Terminal instrument={instrument} all={all} />
}

function Terminal({ instrument, all }: { instrument: Instrument; all: Instrument[] }) {
  const symbol = instrument.symbol
  const navigate = useNavigate()
  const book = useBook(symbol)
  const tape = useTape(symbol)
  const account = useAccount()
  const orders = useLoad('open-orders', () => api.orders({ status: 'OPEN', limit: 200 }))
  useReloadOn(orders.reload, (m) => m.type === 'order.updated')
  const [picked, setPicked] = useState<{ price: number; at: number }>()

  const refresh = () => {
    orders.reload()
    account.reload()
  }

  const best = (side: ReadonlyMap<number, unknown>, pick: (...v: number[]) => number) => (side.size ? pick(...side.keys()) : 0)
  const bid = book.phase === 'live' ? best(book.bids, Math.max) : instrument.bestBid
  const ask = book.phase === 'live' ? best(book.asks, Math.min) : instrument.bestAsk
  const last = tape.trades[0]?.price ?? instrument.lastPrice
  const change = last ? last - instrument.referencePrice : 0
  const halted = (book.phase === 'live' ? book.status : instrument.status) === 'HALTED'
  const position = account.data?.positions.find((p) => p.instrument === symbol)

  return (
    <div className="space-y-3">
      <h1 className="sr-only">Trading terminal for {symbol}</h1>
      <div className="flex flex-wrap items-center gap-x-8 gap-y-2 rounded-md border border-line bg-panel px-4 py-2">
        <label className="flex items-center gap-2">
          <span className="sr-only">Instrument</span>
          <select className="field w-40 text-base font-semibold" value={symbol} onChange={(e) => navigate(`/trade/${e.target.value}`)}>
            {all.map((i) => (
              <option key={i.symbol} value={i.symbol}>
                {i.symbol}
              </option>
            ))}
          </select>
          <span className="hidden text-xs text-muted sm:inline">{instrument.displayName}</span>
        </label>
        <dl className="flex flex-wrap gap-x-8 gap-y-1">
          <Stat label="Last" value={<span data-testid="last-price">{priceOrDash(last)}</span>} />
          <Stat label="vs reference" value={last ? signedMoney(change) : '—'} tone={change} />
          <Stat label="Best bid" value={<span data-testid="best-bid">{priceOrDash(bid)}</span>} />
          <Stat label="Best ask" value={<span data-testid="best-ask">{priceOrDash(ask)}</span>} />
          <Stat label="Spread" value={bid && ask ? money(ask - bid) : '—'} />
          <Stat label="Volume" value={quantity(instrument.volume)} />
        </dl>
        {halted && <span className="ml-auto rounded bg-down-wash px-2 py-1 text-xs font-semibold text-down">Trading halted</span>}
      </div>

      <div className="grid gap-3 lg:grid-cols-[minmax(0,1fr)_17rem_17rem]">
        <div className="grid min-w-0 gap-3 md:grid-cols-[minmax(0,1fr)_15rem]">
          <Panel title="Price" className="min-h-72">
            <LineChart label={`${symbol} trade price`} points={tape.trades.map((t) => ({ at: t.executedAt, cents: t.price }))} />
          </Panel>
          <div className="h-72 md:h-auto [&>section]:h-full md:relative md:[&>section]:absolute md:[&>section]:inset-0">
            <TradeTape {...tape} />
          </div>
        </div>
        <OrderBook book={book} onPick={(price) => setPicked({ price, at: Date.now() })} />
        <OrderEntry instrument={instrument} account={account.data} halted={halted} picked={picked} onConfirmed={refresh} />
      </div>

      <div className="grid gap-3 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <Panel title="Open orders" className="max-h-80">
          <OrderTable compact orders={orders.data?.items} loading={orders.loading} error={orders.error} reload={refresh} empty="You have no open orders." />
        </Panel>
        <Panel title="Account">
          {account.error && !account.data && <ErrorNote error={account.error} onRetry={account.reload} />}
          {!account.data && !account.error && <Skeleton />}
          {account.data && (
            <dl className="grid grid-cols-2 gap-3 p-3">
              <Stat label="Available cash" value={<span data-testid="cash-available">{money(account.data.cashAvailable)}</span>} />
              <Stat label="Reserved cash" value={<span data-testid="cash-reserved">{money(account.data.cashReserved)}</span>} />
              <Stat label={`${symbol} available`} value={<span data-testid="units-available">{quantity(position?.available ?? 0)}</span>} />
              <Stat label={`${symbol} reserved`} value={<span data-testid="units-reserved">{quantity(position?.reserved ?? 0)}</span>} />
              <Stat label="Total value" value={money(account.data.totalValue)} />
              <Stat label="Unrealised P/L" value={signedMoney(account.data.unrealizedPnl)} tone={account.data.unrealizedPnl} />
            </dl>
          )}
        </Panel>
      </div>
    </div>
  )
}
