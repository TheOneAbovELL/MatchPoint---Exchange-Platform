import { useEffect, useState } from 'react'
import { NavLink, Outlet } from 'react-router-dom'
import { useApp } from '../hooks/context'
import { useConnection } from '../hooks/data'
import { api } from '../services/api'
import type { ConnectionState } from '../services/socket'

const connectionText: Record<ConnectionState, { text: string; tone: string }> = {
  live: { text: 'Live', tone: 'bg-up' },
  connecting: { text: 'Connecting', tone: 'bg-warn' },
  reconnecting: { text: 'Reconnecting', tone: 'bg-warn' },
  engine_unavailable: { text: 'Engine unavailable', tone: 'bg-down' },
  offline: { text: 'Offline', tone: 'bg-down' },
}

export function ConnectionBadge({ state }: { state: ConnectionState }) {
  const { text, tone } = connectionText[state]
  return (
    <span role="status" data-testid="connection" className="flex items-center gap-1.5 text-xs text-muted">
      <span aria-hidden="true" className={`size-2 rounded-full ${tone}`} />
      {text}
    </span>
  )
}

function ThemeToggle() {
  const [theme, setTheme] = useState(() => localStorage.getItem('mp-theme') ?? 'dark')
  useEffect(() => {
    document.documentElement.dataset.theme = theme
    localStorage.setItem('mp-theme', theme)
  }, [theme])
  return (
    <button type="button" className="btn-small" onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}>
      {theme === 'dark' ? 'Light theme' : 'Dark theme'}
    </button>
  )
}

export function Layout() {
  const { user } = useApp()
  const connection = useConnection()
  const links =
    user?.role === 'admin'
      ? [{ to: '/admin', label: 'System health' }]
      : [
          { to: '/trade', label: 'Trade' },
          { to: '/markets', label: 'Markets' },
          { to: '/orders', label: 'Orders' },
          { to: '/trades', label: 'Trades' },
          { to: '/portfolio', label: 'Portfolio' },
        ]
  return (
    <div className="flex min-h-screen flex-col">
      <a href="#main" className="sr-only focus:not-sr-only focus:bg-accent focus:p-2 focus:text-accent-ink">
        Skip to content
      </a>
      <header className="flex flex-wrap items-center gap-x-5 gap-y-2 border-b border-line bg-panel px-4 py-2">
        <span className="font-semibold tracking-tight">
          MatchPoint
          <span className="ml-2 rounded border border-warn/60 px-1 text-[10px] font-medium text-warn uppercase">Simulated</span>
        </span>
        <nav aria-label="Main" className="flex flex-wrap gap-1">
          {links.map((link) => (
            <NavLink
              key={link.to}
              to={link.to}
              className={({ isActive }) => `rounded px-2.5 py-1 ${isActive ? 'bg-raised font-semibold' : 'text-muted hover:text-text'}`}
            >
              {link.label}
            </NavLink>
          ))}
        </nav>
        <div className="ml-auto flex flex-wrap items-center gap-3">
          <ConnectionBadge state={connection} />
          <ThemeToggle />
          <span className="text-xs text-muted">{user?.displayName}</span>
          <button type="button" className="btn-small" onClick={() => void api.logout()}>
            Sign out
          </button>
        </div>
      </header>
      {connection === 'engine_unavailable' && (
        <p role="alert" className="border-b border-down/40 bg-down-wash px-4 py-1.5 text-sm">
          The matching engine is unreachable. Orders cannot be confirmed and market data may be stale.
        </p>
      )}
      <main id="main" className="min-w-0 flex-1 p-3">
        <Outlet />
      </main>
    </div>
  )
}
