import { useEffect, useMemo, useState } from 'react'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { Layout } from './components/Layout'
import { Skeleton } from './components/ui'
import { AppContext, useApp } from './hooks/context'
import { AdminPage } from './pages/AdminPage'
import { AuthPage } from './pages/AuthPage'
import { MarketsPage } from './pages/MarketsPage'
import { OrdersPage } from './pages/OrdersPage'
import { PortfolioPage } from './pages/PortfolioPage'
import { TerminalPage } from './pages/TerminalPage'
import { TradesPage } from './pages/TradesPage'
import { currentSession, onSessionChange, refreshSession } from './services/api'
import { MarketSocket, type SocketLike } from './services/socket'
import type { Profile } from './services/types'

const socketURL = () => `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/api/v1/ws`

function Pages() {
  const { user, restoring } = useApp()
  if (restoring) return <Skeleton rows={6} />
  if (!user) {
    return (
      <Routes>
        <Route path="/register" element={<AuthPage mode="register" />} />
        <Route path="/login" element={<AuthPage mode="login" />} />
        <Route path="*" element={<Navigate to="/login" replace />} />
      </Routes>
    )
  }
  const admin = user.role === 'admin'
  const home = admin ? '/admin' : '/trade'
  return (
    // Keyed by user so no data survives a change of account.
    <Routes key={user.id}>
      <Route element={<Layout />}>
        {admin ? (
          <Route path="/admin" element={<AdminPage />} />
        ) : (
          <>
            <Route path="/trade/:symbol?" element={<TerminalPage />} />
            <Route path="/markets" element={<MarketsPage />} />
            <Route path="/orders" element={<OrdersPage />} />
            <Route path="/trades" element={<TradesPage />} />
            <Route path="/portfolio" element={<PortfolioPage />} />
          </>
        )}
        <Route path="*" element={<Navigate to={home} replace />} />
      </Route>
    </Routes>
  )
}

export function App() {
  const socket = useMemo(() => new MarketSocket(() => new WebSocket(socketURL()) as unknown as SocketLike, refreshSession), [])
  const [user, setUser] = useState<Profile | null>(currentSession()?.user ?? null)
  const [restoring, setRestoring] = useState(!currentSession())

  useEffect(() => {
    const stop = onSessionChange((session) => {
      setUser(session?.user ?? null)
      socket.setToken(session?.accessToken ?? null)
    })
    // After a page reload the refresh cookie restores the session.
    void refreshSession().finally(() => setRestoring(false))
    const reconnect = () => socket.setToken(currentSession()?.accessToken ?? null)
    window.addEventListener('online', reconnect)
    return () => {
      stop()
      window.removeEventListener('online', reconnect)
      socket.stop()
    }
  }, [socket])

  const value = useMemo(() => ({ user, restoring, socket }), [user, restoring, socket])
  return (
    <AppContext.Provider value={value}>
      <BrowserRouter>
        <Pages />
      </BrowserRouter>
    </AppContext.Provider>
  )
}
