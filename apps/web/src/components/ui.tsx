import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { statusLabel } from '../lib/format'
import type { OrderStatus, Side } from '../services/types'

/**
 * A region that scrolls must be reachable by keyboard, but only then: a tab stop
 * on every panel would be noise.
 */
function useScrollable() {
  const ref = useRef<HTMLDivElement>(null)
  const [scrolls, setScrolls] = useState(false)
  const measure = () => {
    const element = ref.current
    if (element) setScrolls(element.scrollHeight > element.clientHeight || element.scrollWidth > element.clientWidth)
  }
  // After every render, since new rows can make it overflow...
  useEffect(measure)
  // ...and when the layout changes without one.
  useEffect(() => {
    if (!ref.current || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(ref.current)
    return () => observer.disconnect()
  }, [])
  return { ref, scrolls }
}

export function Panel(props: { title: string; actions?: ReactNode; children: ReactNode; className?: string }) {
  const id = useId()
  const { ref, scrolls } = useScrollable()
  return (
    <section aria-labelledby={id} className={`flex min-h-0 min-w-0 flex-col rounded-md border border-line bg-panel ${props.className ?? ''}`}>
      <header className="flex min-h-9 flex-wrap items-center justify-between gap-2 border-b border-line px-3 py-1">
        <h2 id={id} className="text-xs font-semibold tracking-wide text-muted uppercase">
          {props.title}
        </h2>
        {props.actions}
      </header>
      <div
        ref={ref}
        className="min-h-0 flex-1 overflow-auto"
        {...(scrolls ? { tabIndex: 0, role: 'group', 'aria-label': `${props.title}, scrollable` } : {})}
      >
        {props.children}
      </div>
    </section>
  )
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="px-3 py-6 text-center text-muted">{children}</p>
}

export function ErrorNote({ error, onRetry }: { error: Error; onRetry?: () => void }) {
  return (
    <div role="alert" className="m-3 flex flex-wrap items-center justify-between gap-2 rounded border border-down/50 bg-down-wash px-3 py-2">
      <span>{error.message}</span>
      {onRetry && (
        <button type="button" className="btn-small" onClick={onRetry}>
          Try again
        </button>
      )}
    </div>
  )
}

export function Skeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div role="status" aria-label="Loading" className="space-y-2 p-3">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="h-4 animate-pulse rounded bg-raised" />
      ))}
    </div>
  )
}

const statusTone: Record<OrderStatus, string> = {
  ACCEPTED: 'text-accent',
  PARTIALLY_FILLED: 'text-warn',
  FILLED: 'text-up',
  CANCELLED: 'text-muted',
  EXPIRED: 'text-muted',
  REJECTED: 'text-down',
}

export function Status({ status }: { status: OrderStatus }) {
  return <span className={`text-xs font-semibold ${statusTone[status]}`}>{statusLabel(status)}</span>
}

export function SideText({ side }: { side: Side }) {
  return <span className={`font-semibold ${side === 'BUY' ? 'text-up' : 'text-down'}`}>{side === 'BUY' ? 'Buy' : 'Sell'}</span>
}

export function Stat({ label, value, tone }: { label: string; value: ReactNode; tone?: number }) {
  const colour = tone === undefined || tone === 0 ? '' : tone > 0 ? 'text-up' : 'text-down'
  return (
    <div className="min-w-0">
      <dt className="text-xs text-muted">{label}</dt>
      <dd className={`truncate font-mono text-base tabular-nums ${colour}`}>{value}</dd>
    </div>
  )
}

export function Tabs<T extends string>(props: { label: string; value: T; options: { value: T; label: string }[]; onChange: (value: T) => void }) {
  return (
    <div role="group" aria-label={props.label} className="flex flex-wrap gap-1">
      {props.options.map((option) => (
        <button
          key={option.value}
          type="button"
          aria-pressed={props.value === option.value}
          className={`btn-small ${props.value === option.value ? 'border-accent text-accent' : 'text-muted'}`}
          onClick={() => props.onChange(option.value)}
        >
          {option.label}
        </button>
      ))}
    </div>
  )
}

export function Dialog({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  const id = useId()
  useEffect(() => {
    const dialog = ref.current
    // showModal traps focus and restores it on close.
    if (dialog && !dialog.open) {
      if (dialog.showModal) dialog.showModal()
      else dialog.setAttribute('open', '')
    }
    return () => dialog?.close?.()
  }, [])
  return (
    <dialog
      ref={ref}
      aria-labelledby={id}
      onCancel={(event) => {
        event.preventDefault()
        onClose()
      }}
      className="m-auto w-[min(32rem,calc(100vw-2rem))] rounded-md border border-line bg-panel p-0 text-text backdrop:bg-black/60"
    >
      <header className="flex items-center justify-between border-b border-line px-4 py-2">
        <h2 id={id} className="font-semibold">
          {title}
        </h2>
        <button type="button" className="btn-small" onClick={onClose}>
          Close
        </button>
      </header>
      <div className="max-h-[70vh] overflow-auto p-4">{children}</div>
    </dialog>
  )
}
