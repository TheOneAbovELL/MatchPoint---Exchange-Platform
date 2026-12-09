import { useRef, useState, type FormEvent } from 'react'
import { LineChart } from '../components/LineChart'
import { Empty, ErrorNote, Panel, Skeleton, Stat } from '../components/ui'
import { useApp } from '../hooks/context'
import { useAccount, useLoad, useReloadOn } from '../hooks/data'
import { usePaged } from '../hooks/pages'
import { dateTime, humanise, money, parsePrice, quantity, signedMoney } from '../lib/format'
import { api, ApiError, newIdempotencyKey } from '../services/api'

const tone = (value: number) => (value > 0 ? 'text-up' : value < 0 ? 'text-down' : '')

function Deposit({ accountId, onDone }: { accountId: string; onDone: () => void }) {
  const [amount, setAmount] = useState('')
  const [message, setMessage] = useState<{ text: string; bad: boolean }>()
  const [busy, setBusy] = useState(false)
  const attempt = useRef<{ amount: number; key: string }>(undefined)

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    const cents = parsePrice(amount)
    if (cents === null) {
      setMessage({ text: 'Enter an amount such as 5000.00.', bad: true })
      return
    }
    // Retrying the same amount reuses the key, so it cannot be credited twice.
    if (attempt.current?.amount !== cents) attempt.current = { amount: cents, key: newIdempotencyKey() }
    setBusy(true)
    try {
      await api.deposit(accountId, cents, attempt.current.key)
      attempt.current = undefined
      setAmount('')
      setMessage({ text: `Added ${money(cents)} of simulated cash.`, bad: false })
      onDone()
    } catch (error) {
      if (!(error instanceof ApiError && error.outcomeUnknown)) attempt.current = undefined
      setMessage({ text: (error as Error).message, bad: true })
    } finally {
      setBusy(false)
    }
  }

  return (
    <form onSubmit={submit} className="flex flex-wrap items-end gap-2 p-3" noValidate>
      <label className="text-xs text-muted">
        Add simulated cash
        <input className="field num mt-0.5 w-40" inputMode="decimal" placeholder="5000.00" value={amount} onChange={(e) => setAmount(e.target.value)} />
      </label>
      <button type="submit" className="btn" disabled={busy}>
        {busy ? 'Adding…' : 'Deposit'}
      </button>
      <p role="status" className={`text-xs ${message?.bad ? 'text-down' : 'text-up'}`}>
        {message?.text}
      </p>
    </form>
  )
}

export function PortfolioPage() {
  const { user } = useApp()
  const accountId = user?.accountId ?? ''
  const account = useAccount()
  const performance = useLoad('performance', api.performance)
  const ledger = usePaged(`ledger:${accountId}`, (before) => api.ledger(accountId, before))
  useReloadOn(performance.reload, (m) => m.type === 'order.updated')
  useReloadOn(ledger.refresh, (m) => m.type === 'account.updated')

  if (!account.data) {
    return account.error ? <ErrorNote error={account.error} onRetry={account.reload} /> : <Skeleton rows={8} />
  }
  const a = account.data

  return (
    <div className="space-y-3">
      <h1 className="text-lg font-semibold">Portfolio</h1>
      <dl className="grid grid-cols-2 gap-3 rounded-md border border-line bg-panel p-4 sm:grid-cols-3 lg:grid-cols-6">
        <Stat label="Total value" value={money(a.totalValue)} />
        <Stat label="Available cash" value={<span data-testid="portfolio-cash">{money(a.cashAvailable)}</span>} />
        <Stat label="Reserved cash" value={money(a.cashReserved)} />
        <Stat label="Holdings value" value={money(a.marketValue)} />
        <Stat label="Realised P/L" value={signedMoney(a.realizedPnl)} tone={a.realizedPnl} />
        <Stat label="Unrealised P/L" value={signedMoney(a.unrealizedPnl)} tone={a.unrealizedPnl} />
      </dl>
      <p className="text-xs text-muted">
        Holdings are valued at the last trade price, or at the reference price before the first trade. Cost is the average purchase price.
      </p>

      <Panel title="Positions">
        <table className="data-table">
          <thead>
            <tr>
              <th>Instrument</th>
              <th className="num">Quantity</th>
              <th className="num">Available</th>
              <th className="num">Reserved</th>
              <th className="num">Average price</th>
              <th className="num">Mark price</th>
              <th className="num">Value</th>
              <th className="num">Unrealised</th>
              <th className="num">Realised</th>
            </tr>
          </thead>
          <tbody>
            {a.positions.map((p) => (
              <tr key={p.instrument}>
                <td>{p.instrument}</td>
                <td className="num">{quantity(p.quantity)}</td>
                <td className="num">{quantity(p.available)}</td>
                <td className="num">{quantity(p.reserved)}</td>
                <td className="num">{p.quantity ? money(p.averagePrice) : '—'}</td>
                <td className="num">{money(p.markPrice)}</td>
                <td className="num">{money(p.marketValue)}</td>
                <td className={`num ${tone(p.unrealizedPnl)}`}>{signedMoney(p.unrealizedPnl)}</td>
                <td className={`num ${tone(p.realizedPnl)}`}>{signedMoney(p.realizedPnl)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </Panel>

      <div className="grid gap-3 lg:grid-cols-2">
        <Panel title="Realised P/L over time" className="min-h-64">
          {performance.error && <ErrorNote error={performance.error} onRetry={performance.reload} />}
          <LineChart label="Cumulative realised profit and loss" points={(performance.data?.items ?? []).map((p) => ({ at: p.executedAt, cents: p.cumulative }))} />
        </Panel>
        <Panel title="Account history" className="max-h-96">
          <Deposit
            accountId={accountId}
            onDone={() => {
              account.reload()
              ledger.reload()
            }}
          />
          {ledger.error && <ErrorNote error={ledger.error} onRetry={ledger.reload} />}
          {!ledger.items && !ledger.error && <Skeleton />}
          {ledger.items?.length === 0 && <Empty>No ledger entries yet.</Empty>}
          {ledger.items && ledger.items.length > 0 && (
            <table className="data-table" data-testid="ledger">
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Entry</th>
                  <th>Asset</th>
                  <th>Bucket</th>
                  <th className="num">Amount</th>
                </tr>
              </thead>
              <tbody>
                {ledger.items.map((entry) => (
                  <tr key={`${entry.sequence}-${entry.leg}`}>
                    <td className="text-muted">{dateTime(entry.createdAt)}</td>
                    <td>
                      {humanise(entry.entryType)}
                      {entry.tradeId ? ` · trade #${entry.tradeId}` : entry.orderId ? ` · order #${entry.orderId}` : ''}
                    </td>
                    <td>{entry.asset}</td>
                    <td className="text-muted">{humanise(entry.bucket)}</td>
                    <td className={`num ${tone(entry.amount)}`}>
                      {entry.asset === 'CASH' ? signedMoney(entry.amount) : `${entry.amount > 0 ? '+' : '−'}${quantity(Math.abs(entry.amount))}`}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          {ledger.hasMore && (
            <button type="button" className="btn m-3" disabled={ledger.loadingMore} onClick={() => void ledger.more()}>
              {ledger.loadingMore ? 'Loading…' : 'Load older entries'}
            </button>
          )}
        </Panel>
      </div>
    </div>
  )
}
