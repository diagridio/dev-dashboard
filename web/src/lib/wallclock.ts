export function elapsed(createdAt: string, endedAt?: string | null, now?: number): string {
  const start = Date.parse(createdAt)
  if (isNaN(start)) return ''
  const end = endedAt ? Date.parse(endedAt) : (now ?? Date.now())
  let secs = Math.max(0, Math.floor((end - start) / 1000))
  const h = Math.floor(secs / 3600); secs -= h * 3600
  const m = Math.floor(secs / 60); const s = secs - m * 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`
}

/** Format elapsed time as M:SS.t (tenths of a second, no zero-padded minutes). */
export function elapsedTenths(createdAt: string, endedAt?: string | null, now?: number): string {
  const start = Date.parse(createdAt)
  if (isNaN(start)) return ''
  const end = endedAt ? Date.parse(endedAt) : (now ?? Date.now())
  const ms = Math.max(0, end - start)
  const totalSecs = ms / 1000
  const h = Math.floor(totalSecs / 3600)
  const m = Math.floor((totalSecs % 3600) / 60)
  const s = Math.floor(totalSecs % 60)
  const t = Math.floor((ms % 1000) / 100)
  const pad = (n: number) => String(n).padStart(2, '0')
  if (h > 0) return `${h}:${pad(m)}:${pad(s)}.${t}`
  return `${m}:${pad(s)}.${t}`
}

/**
 * Format the signed offset between two timestamps as +[Hh][Mm]S.SSs.
 * Minutes appear only at >= 60s, hours only at >= 60m; seconds always carry
 * two decimals. Negative deltas clamp to +0.00s. Returns '' on bad input.
 */
export function formatOffset(fromTs: string | undefined, toTs: string | undefined): string {
  if (!fromTs || !toTs) return ''
  const from = Date.parse(fromTs)
  const to = Date.parse(toTs)
  if (isNaN(from) || isNaN(to)) return ''
  const totalSecs = Math.max(0, to - from) / 1000
  const h = Math.floor(totalSecs / 3600)
  const m = Math.floor((totalSecs % 3600) / 60)
  const s = totalSecs % 60
  let out = '+'
  if (h > 0) out += `${h}h`
  if (h > 0 || m > 0) out += `${m}m`
  out += `${s.toFixed(2)}s`
  return out
}

/** Split a timestamp into localized date and time parts, or undefined on bad input. */
export function formatDateTimeParts(
  ts: string | undefined,
): { date: string; time: string } | undefined {
  if (!ts) return undefined
  const d = new Date(ts)
  if (isNaN(d.getTime())) return undefined
  return { date: d.toLocaleDateString(), time: d.toLocaleTimeString() }
}

/** Format a timestamp as localized "date - time", or undefined on bad input. */
export function formatDateTime(ts: string | undefined): string | undefined {
  const parts = formatDateTimeParts(ts)
  return parts && `${parts.date} - ${parts.time}`
}

/** Render whole seconds as "12s" (<1min) or "1m 05s" (>=1min). */
function wholeSecs(secs: number): string {
  if (secs < 60) return `${secs}s`
  const m = Math.floor(secs / 60)
  return `${m}m ${String(secs % 60).padStart(2, '0')}s`
}

/**
 * Format a millisecond duration compactly: "340ms" (<1s), "1.2s" (<10s),
 * "12s" (<1min), "1m 05s" (>=1min). Returns '' for NaN or negative input.
 */
export function formatDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return ''
  if (ms < 1000) return `${Math.round(ms)}ms`
  if (ms < 10000) return `${(ms / 1000).toFixed(1)}s`
  return wholeSecs(Math.round(ms / 1000))
}

/**
 * Format a millisecond duration in whole seconds only ("9s", "1m 05s"), for
 * ticking values: 'ceil' for countdowns (never "0s" before the moment),
 * 'floor' for elapsed times, 'round' for fixed spans. Returns '' for NaN or
 * negative input.
 */
export function formatWholeSeconds(ms: number, mode: 'ceil' | 'floor' | 'round'): string {
  if (!Number.isFinite(ms) || ms < 0) return ''
  return wholeSecs(Math[mode](ms / 1000))
}
