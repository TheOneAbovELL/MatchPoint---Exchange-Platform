import { useState } from 'react'
import type { List } from '../services/types'
import { useLoad } from './data'

/** Cursor pagination: the first page refreshes, older pages are appended. */
export function usePaged<T>(key: string, fetchPage: (before?: string) => Promise<List<T>>) {
  const first = useLoad(key, () => fetchPage())
  const [older, setOlder] = useState<{ key: string; items: T[]; cursor?: string }>()
  const [loadingMore, setLoadingMore] = useState(false)
  const [moreError, setMoreError] = useState<Error>()

  const extra = older?.key === key ? older : undefined
  const cursor = extra ? extra.cursor : first.data?.nextCursor

  const more = async () => {
    if (!cursor) return
    setLoadingMore(true)
    setMoreError(undefined)
    try {
      const page = await fetchPage(cursor)
      setOlder({ key, items: [...(extra?.items ?? []), ...page.items], cursor: page.nextCursor })
    } catch (error) {
      setMoreError(error as Error)
    } finally {
      setLoadingMore(false)
    }
  }

  const reload = () => {
    setOlder(undefined)
    first.reload()
  }

  return {
    items: first.data ? [...first.data.items, ...(extra?.items ?? [])] : undefined,
    meta: first.data?.meta,
    loading: first.loading,
    error: first.error ?? moreError,
    hasMore: Boolean(cursor),
    loadingMore,
    more,
    reload,
    /** Refreshes the newest page, keeping older ones. */
    refresh: first.reload,
  }
}
