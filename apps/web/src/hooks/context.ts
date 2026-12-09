import { createContext, useContext } from 'react'
import type { MarketSocket } from '../services/socket'
import type { Profile } from '../services/types'

export interface AppContextValue {
  user: Profile | null
  /** True until the stored session has been checked. */
  restoring: boolean
  socket: MarketSocket
}

export const AppContext = createContext<AppContextValue | null>(null)

export function useApp(): AppContextValue {
  const value = useContext(AppContext)
  if (!value) throw new Error('AppContext is missing')
  return value
}
