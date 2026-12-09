// All money is integer cents. Formatting and parsing never go through floating
// point arithmetic, so what is shown is exactly what is stored.

const grouped = new Intl.NumberFormat('en-US', { maximumFractionDigits: 0 })

export function money(cents: number): string {
  const sign = cents < 0 ? '−' : ''
  const absolute = Math.abs(cents)
  const fraction = String(absolute % 100).padStart(2, '0')
  return `${sign}${grouped.format((absolute - (absolute % 100)) / 100)}.${fraction}`
}

/** For profit and loss: always signed, so colour is never the only cue. */
export const signedMoney = (cents: number) => (cents > 0 ? `+${money(cents)}` : money(cents))

export const quantity = (value: number) => grouped.format(value)

export const priceOrDash = (cents: number) => (cents > 0 ? money(cents) : '—')

/** "101.5" -> 10150. Returns null for anything that is not a plain price. */
export function parsePrice(text: string): number | null {
  const match = /^\s*(\d{1,9})(?:\.(\d{1,2}))?\s*$/.exec(text)
  if (!match) return null
  const cents = Number(match[1]) * 100 + Number((match[2] ?? '').padEnd(2, '0'))
  return cents > 0 ? cents : null
}

/** Positive whole number, or null. */
export function parseQuantity(text: string): number | null {
  if (!/^\s*\d{1,9}\s*$/.test(text)) return null
  const value = Number(text)
  return value > 0 ? value : null
}

export const time = (iso: string) =>
  new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', second: '2-digit' })

export const dateTime = (iso: string) =>
  new Date(iso).toLocaleString('en-GB', { day: '2-digit', month: 'short', hour: '2-digit', minute: '2-digit', second: '2-digit' })

const words: Record<string, string> = {
  ACCEPTED: 'Open',
  PARTIALLY_FILLED: 'Partially filled',
  FILLED: 'Filled',
  CANCELLED: 'Cancelled',
  REJECTED: 'Rejected',
  EXPIRED: 'Expired',
}
export const statusLabel = (status: string) => words[status] ?? status

export const humanise = (code: string) => (code ? code.charAt(0) + code.slice(1).toLowerCase().replaceAll('_', ' ') : '')
