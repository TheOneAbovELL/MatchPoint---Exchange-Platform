import { useState } from 'react'
import { ErrorNote, Panel, Skeleton, Stat } from '../components/ui'
import { useLoad } from '../hooks/data'
import { dateTime, quantity } from '../lib/format'
import { api } from '../services/api'
import type { Latency, Reconciliation } from '../services/types'

const REFRESH_MS = 3_000

const micros = (value: number) => (value >= 1000 ? `${(value / 1000).toFixed(2)} ms` : `${value.toFixed(1)} µs`)

const duration = (seconds: number) => {
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  return h ? `${h}h ${m}m` : m ? `${m}m ${seconds % 60}s` : `${seconds}s`
}

function Row({ name, value }: { name: string; value: Latency }) {
  return (
    <tr>
      <td>{name}</td>
      <td className="num">{quantity(value.count)}</td>
      <td className="num">{micros(value.p50Micros)}</td>
      <td className="num">{micros(value.p95Micros)}</td>
      <td className="num">{micros(value.p99Micros)}</td>
      <td className="num">{micros(value.maxMicros)}</td>
    </tr>
  )
}

export function AdminPage() {
  const status = useLoad('status', api.engineStatus, REFRESH_MS)
  const metrics = useLoad('metrics', api.engineMetrics, REFRESH_MS)
  const recovery = useLoad('recovery', api.engineRecovery, REFRESH_MS)
  const instruments = useLoad('instruments', api.instruments, REFRESH_MS)
  const [report, setReport] = useState<Reconciliation>()
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)

  const run = async (action: () => Promise<string>) => {
    setBusy(true)
    setMessage('')
    try {
      setMessage(await action())
    } catch (error) {
      setMessage((error as Error).message)
    } finally {
      setBusy(false)
      status.reload()
      instruments.reload()
    }
  }

  const s = status.data
  const m = metrics.data
  const r = recovery.data

  return (
    <div className="space-y-3">
      <h1 className="text-lg font-semibold">System health</h1>
      {status.error && <ErrorNote error={status.error} onRetry={status.reload} />}
      {!s && !status.error && <Skeleton rows={8} />}
      {s && (
        <dl className="grid grid-cols-2 gap-3 rounded-md border border-line bg-panel p-4 sm:grid-cols-4 lg:grid-cols-6">
          <Stat label="Engine" value={<span data-testid="engine-state">{status.error ? 'UNREACHABLE' : s.state}</span>} tone={s.state === 'READY' && !status.error ? 1 : -1} />
          <Stat label="Engine uptime" value={duration(s.uptimeSeconds)} />
          <Stat label="Event sequence" value={quantity(s.sequence)} />
          <Stat label="Last snapshot" value={quantity(s.snapshotSequence)} />
          <Stat label="Projection lag" value={`${quantity(s.projectionLag)} events`} tone={s.projectionLag > 1000 ? -1 : 0} />
          <Stat label="Log size" value={`${(s.walBytes / 1024).toFixed(0)} KiB`} />
          <Stat label="Open orders" value={quantity(s.openOrders)} />
          <Stat label="Accounts" value={quantity(s.accounts)} />
          <Stat label="WebSocket clients" value={quantity(s.wsConnections)} />
          <Stat label="Database" value={s.databaseUp ? 'Up' : 'Down'} tone={s.databaseUp ? 1 : -1} />
          <Stat label="Redis" value={s.redisUp ? 'Up' : 'Down'} tone={s.redisUp ? 1 : -1} />
          <Stat label="Durability" value={<span className="text-xs">{s.durability}</span>} />
        </dl>
      )}
      {s?.failure && <ErrorNote error={new Error(s.failure)} />}
      {s?.projection.error && <ErrorNote error={new Error(`Projection: ${s.projection.error}`)} />}

      {m && (
        <>
          <Panel title="Processing since engine start">
            <dl className="grid grid-cols-2 gap-3 p-3 sm:grid-cols-4 lg:grid-cols-8">
              <Stat label="Orders received" value={quantity(m.ordersReceived)} />
              <Stat label="Accepted" value={quantity(m.ordersAccepted)} />
              <Stat label="Rejected" value={quantity(m.ordersRejected)} />
              <Stat label="Executions" value={quantity(m.tradesExecuted)} />
              <Stat label="Orders / s" value={m.ordersPerSecond.toFixed(1)} />
              <Stat label="Trades / s" value={m.tradesPerSecond.toFixed(1)} />
              <Stat label="API 5xx rate" value={`${(m.errorRate * 100).toFixed(2)}%`} tone={m.errorRate > 0.01 ? -1 : 0} />
              <Stat label="Slow clients cut" value={quantity(m.wsSlowConsumers)} />
            </dl>
          </Panel>
          <Panel title="Engine latency">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Stage</th>
                  <th className="num">Samples</th>
                  <th className="num">p50</th>
                  <th className="num">p95</th>
                  <th className="num">p99</th>
                  <th className="num">Max</th>
                </tr>
              </thead>
              <tbody>
                <Row name="Matching decision" value={m.matchingLatency} />
                <Row name="Log append and sync" value={m.syncLatency} />
                <Row name="Whole command" value={m.commandLatency} />
              </tbody>
            </table>
          </Panel>
        </>
      )}

      <div className="grid gap-3 lg:grid-cols-2">
        <Panel title="Last recovery">
          {r ? (
            <div className="space-y-2 p-3">
              <dl className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                <Stat label="Result" value={<span data-testid="recovery-result">{r.succeeded ? 'Succeeded' : 'Failed'}</span>} tone={r.succeeded ? 1 : -1} />
                <Stat label="Duration" value={micros(r.durationMicros)} />
                <Stat label="From snapshot" value={quantity(r.snapshotSequence)} />
                <Stat label="Events replayed" value={quantity(r.replayedEvents)} />
                <Stat label="Incomplete bytes dropped" value={quantity(r.truncatedBytes)} />
                <Stat label="Completed" value={<span className="text-xs">{dateTime(r.completedAt)}</span>} />
              </dl>
              {r.failure && <p className="text-down">{r.failure}</p>}
              {r.warnings.map((warning) => (
                <p key={warning} className="text-xs text-warn">
                  {warning}
                </p>
              ))}
            </div>
          ) : (
            <Skeleton />
          )}
        </Panel>

        <Panel title="Operations">
          <div className="space-y-3 p-3">
            <div className="flex flex-wrap gap-2">
              <button
                type="button"
                className="btn"
                disabled={busy}
                onClick={() =>
                  void run(async () => {
                    const result = await api.reconcile()
                    setReport(result)
                    return result.consistent ? 'Reconciliation passed.' : 'Reconciliation found violations.'
                  })
                }
              >
                Reconcile ledger
              </button>
              <button type="button" className="btn" disabled={busy} onClick={() => void run(async () => `Snapshot written at event ${(await api.snapshot()).sequence}.`)}>
                Take snapshot
              </button>
            </div>
            <p role="status" className="text-sm">
              {message}
            </p>
            {report && (
              <ul className="text-xs">
                <li className="text-muted">
                  Engine checked at event {report.engineSequence}; database at {report.projectionSequence}.
                </li>
                {[...report.engineViolations, ...report.databaseViolations].map((v) => (
                  <li key={v} className="text-down">
                    {v}
                  </li>
                ))}
              </ul>
            )}
            <table className="data-table">
              <thead>
                <tr>
                  <th>Instrument</th>
                  <th>Session</th>
                  <th>
                    <span className="sr-only">Change</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {instruments.data?.items.map((i) => (
                  <tr key={i.symbol}>
                    <td>{i.symbol}</td>
                    <td className={i.status === 'HALTED' ? 'text-down' : 'text-up'}>{i.status === 'HALTED' ? 'Halted' : 'Open'}</td>
                    <td className="text-right">
                      <button
                        type="button"
                        className="btn-small"
                        disabled={busy}
                        aria-label={`${i.status === 'HALTED' ? 'Resume' : 'Halt'} ${i.symbol}`}
                        onClick={() =>
                          void run(async () => {
                            const next = i.status === 'HALTED' ? 'ACTIVE' : 'HALTED'
                            await api.setInstrumentStatus(i.symbol, next)
                            return `${i.symbol} is now ${next === 'HALTED' ? 'halted' : 'open'}.`
                          })
                        }
                      >
                        {i.status === 'HALTED' ? 'Resume' : 'Halt'}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Panel>
      </div>
    </div>
  )
}
