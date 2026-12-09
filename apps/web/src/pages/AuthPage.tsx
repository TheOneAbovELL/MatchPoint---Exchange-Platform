import { useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { api, ApiError } from '../services/api'

export function AuthPage({ mode }: { mode: 'login' | 'register' }) {
  const register = mode === 'register'
  const [email, setEmail] = useState('')
  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [invalid, setInvalid] = useState<'email' | 'name' | 'password'>()

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    const fail = (field: typeof invalid, message: string) => {
      setInvalid(field)
      setError(message)
    }
    if (!/^[^\s@]+@[^\s@]+$/.test(email.trim())) return fail('email', 'Enter a valid email address.')
    if (register && !name.trim()) return fail('name', 'Enter a display name.')
    if (register && password.length < 10) return fail('password', 'Use at least 10 characters.')
    if (!password) return fail('password', 'Enter your password.')
    setError('')
    setInvalid(undefined)
    setBusy(true)
    try {
      // A successful sign-in changes the session, which redirects.
      if (register) await api.register(email.trim(), name.trim(), password)
      else await api.login(email.trim(), password)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Sign-in failed.')
    } finally {
      setBusy(false)
    }
  }

  const described = (field: typeof invalid) => (invalid === field ? { 'aria-invalid': true, 'aria-describedby': 'auth-error' } : {})

  return (
    <main className="grid min-h-screen place-items-center p-4">
      <div className="w-full max-w-sm rounded-md border border-line bg-panel p-6">
        <h1 className="text-xl font-semibold">{register ? 'Create your account' : 'Sign in to MatchPoint'}</h1>
        <p className="mt-1 mb-5 text-sm text-muted">A simulated exchange. No real money or securities.</p>
        <form onSubmit={submit} noValidate className="space-y-3">
          <div>
            <label className="label" htmlFor="email">
              Email
            </label>
            <input id="email" className="field" type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} {...described('email')} />
          </div>
          {register && (
            <div>
              <label className="label" htmlFor="name">
                Display name
              </label>
              <input id="name" className="field" autoComplete="nickname" maxLength={60} value={name} onChange={(e) => setName(e.target.value)} {...described('name')} />
            </div>
          )}
          <div>
            <label className="label" htmlFor="password">
              Password
            </label>
            <input
              id="password"
              className="field"
              type="password"
              autoComplete={register ? 'new-password' : 'current-password'}
              maxLength={128}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              {...described('password')}
            />
            {register && <p className="mt-1 text-xs text-muted">10 characters or more.</p>}
          </div>
          {error && (
            <p id="auth-error" role="alert" className="text-sm text-down">
              {error}
            </p>
          )}
          <button type="submit" className="btn-primary w-full" disabled={busy}>
            {busy ? 'Please wait…' : register ? 'Create account' : 'Sign in'}
          </button>
        </form>
        <p className="mt-4 text-sm text-muted">
          {register ? 'Already have an account? ' : 'New here? '}
          <Link className="text-accent underline" to={register ? '/login' : '/register'}>
            {register ? 'Sign in' : 'Create an account'}
          </Link>
        </p>
      </div>
    </main>
  )
}
