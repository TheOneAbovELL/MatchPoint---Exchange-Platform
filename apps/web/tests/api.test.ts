import { describe, expect, it, vi } from 'vitest'
import { api, currentSession, onSessionChange } from '../src/services/api'

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status })
const session = (token: string) => ({
  accessToken: token,
  accessTokenExpiresAt: new Date(Date.now() + 15 * 60_000).toISOString(),
  user: { id: 'u', email: 'a@b', displayName: 'A', role: 'user' },
})
const unauthorised = () => json(401, { error: { code: 'UNAUTHENTICATED', message: 'sign in to continue' }, requestId: 'r' })

function server(handler: (url: string, init: RequestInit) => Response) {
  const calls: { url: string; auth?: string }[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    calls.push({ url, auth: (init.headers as Record<string, string> | undefined)?.Authorization })
    return handler(url, init)
  }))
  return calls
}

describe('session handling', () => {
  it('refreshes an expired token once and repeats the request', async () => {
    server(() => json(200, session('first')))
    await api.login('a@b', 'password-123')
    const calls = server((url, init) => {
      if (url.endsWith('/auth/refresh')) {
        expect((init.headers as Record<string, string>)['X-Requested-With']).toBe('matchpoint')
        return json(200, session('second'))
      }
      const auth = (init.headers as Record<string, string>).Authorization
      return auth === 'Bearer second' ? json(200, { items: [] }) : unauthorised()
    })
    await expect(api.instruments()).resolves.toEqual({ items: [] })
    expect(calls.map((c) => c.url)).toEqual(['/api/v1/instruments', '/api/v1/auth/refresh', '/api/v1/instruments'])
  })

  it('signs out when the refresh is refused', async () => {
    server(() => json(200, session('first')))
    await api.login('a@b', 'password-123')
    const seen: unknown[] = []
    const stop = onSessionChange((s) => seen.push(s))
    server(unauthorised)
    await expect(api.instruments()).rejects.toMatchObject({ code: 'UNAUTHENTICATED' })
    expect(currentSession()).toBeNull()
    expect(seen).toContain(null)
    stop()
  })

  it('reports a gateway failure as an unknown outcome', async () => {
    server(() => new Response('<html>bad gateway</html>', { status: 502 }))
    await expect(api.submitOrder({ instrument: 'ALPHA', side: 'BUY', type: 'MARKET', quantity: 1 }, 'k')).rejects.toMatchObject({
      outcomeUnknown: true,
    })
  })
})
