import { ColorType, createChart, LineSeries, type IChartApi, type ISeriesApi, type UTCTimestamp } from 'lightweight-charts'
import { useEffect, useRef } from 'react'
import { money } from '../lib/format'

export interface ChartPoint {
  /** ISO time */
  at: string
  cents: number
}

/** One value per second (the chart needs strictly increasing times). */
export function toSeries(points: ChartPoint[]) {
  const bySecond = new Map<number, number>()
  for (const point of [...points].sort((a, b) => a.at.localeCompare(b.at))) {
    bySecond.set(Math.floor(Date.parse(point.at) / 1000), point.cents)
  }
  return [...bySecond].sort((a, b) => a[0] - b[0]).map(([time, cents]) => ({ time: time as UTCTimestamp, value: cents }))
}

const css = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name).trim()

export function LineChart({ points, label }: { points: ChartPoint[]; label: string }) {
  const container = useRef<HTMLDivElement>(null)
  const chart = useRef<IChartApi>(null)
  const series = useRef<ISeriesApi<'Line'>>(null)

  useEffect(() => {
    const element = container.current
    if (!element) return
    const instance = createChart(element, {
      autoSize: true,
      localization: { priceFormatter: (value: number) => money(Math.round(value)) },
      timeScale: { timeVisible: true, secondsVisible: true },
    })
    // Values are whole cents; without minMove a flat series gets repeated labels.
    const line = instance.addSeries(LineSeries, {
      lineWidth: 2,
      priceFormat: { type: 'custom', minMove: 1, formatter: (value: number) => money(Math.round(value)) },
    })
    const paint = () => {
      instance.applyOptions({
        layout: { background: { type: ColorType.Solid, color: 'transparent' }, textColor: css('--muted') },
        grid: { vertLines: { color: css('--line') }, horzLines: { color: css('--line') } },
        rightPriceScale: { borderColor: css('--line') },
        timeScale: { borderColor: css('--line') },
      })
      line.applyOptions({ color: css('--accent') })
    }
    paint()
    const theme = new MutationObserver(paint)
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
    chart.current = instance
    series.current = line
    return () => {
      theme.disconnect()
      instance.remove()
      chart.current = null
      series.current = null
    }
  }, [])

  useEffect(() => {
    series.current?.setData(toSeries(points))
    chart.current?.timeScale().fitContent()
  }, [points])

  const last = points.length ? toSeries(points).at(-1)!.value : null
  return (
    <div className="relative h-full min-h-48 w-full">
      {/* A figure, not an image: the chart library renders a link inside. */}
      <div ref={container} className="absolute inset-0" role="figure" aria-label={`${label}${last === null ? ', no data' : `, latest ${money(last)}`}`} />
      {points.length === 0 && <p className="absolute inset-0 grid place-items-center text-muted">No data yet.</p>}
    </div>
  )
}
