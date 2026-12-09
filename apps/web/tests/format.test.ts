import { describe, expect, it } from 'vitest'
import { money, parsePrice, parseQuantity, signedMoney } from '../src/lib/format'
import { toSeries } from '../src/components/LineChart'

describe('money', () => {
  it('formats integer cents exactly', () => {
    expect(money(0)).toBe('0.00')
    expect(money(5)).toBe('0.05')
    expect(money(123456789)).toBe('1,234,567.89')
    expect(money(-250)).toBe('−2.50')
    expect(signedMoney(250)).toBe('+2.50')
  })

  it('parses prices without floating point error', () => {
    expect(parsePrice('1.1')).toBe(110)
    expect(parsePrice('0.29')).toBe(29) // 0.29 * 100 is not 29 in floating point
    expect(parsePrice(' 12 ')).toBe(1200)
    for (const bad of ['', '0', '-1', '1.234', '1e3', '1,5', 'abc', '.5']) expect(parsePrice(bad)).toBeNull()
  })

  it('accepts only positive whole quantities', () => {
    expect(parseQuantity('15')).toBe(15)
    for (const bad of ['0', '-2', '1.5', '', 'ten']) expect(parseQuantity(bad)).toBeNull()
  })
})

describe('chart series', () => {
  it('keeps the last value of each second in time order', () => {
    expect(
      toSeries([
        { at: '2026-01-01T00:00:02.000Z', cents: 3 },
        { at: '2026-01-01T00:00:01.100Z', cents: 1 },
        { at: '2026-01-01T00:00:01.900Z', cents: 2 },
      ]).map((p) => p.value),
    ).toEqual([2, 3])
  })
})
