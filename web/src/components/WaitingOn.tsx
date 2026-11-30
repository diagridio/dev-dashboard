import type { JSX } from 'react'
import { Link } from 'react-router-dom'
import type { OpenItem } from '../lib/openItems'
import { eventAnchorId } from '../lib/eventOrder'
import { formatDateTime, formatWholeSeconds } from '../lib/wallclock'
import type { WorkflowStatus } from '../types/workflow'

const MAX_CHIPS = 4

const EMPTY_MESSAGE =
  "Nothing open in the history. Some SDKs don't record an external-event wait that has no timeout: SDKs older than Dapr 1.18, the JS SDK, and .NET's WaitForExternalEventAsync without a timeout."

/** `<prefix><whole seconds, rounded up>` until `fireAt`, or `due` once that moment has passed. */
function countdown(prefix: string, fireAt: string | undefined, now: number): string {
  const ms = fireAt ? Date.parse(fireAt) - now : NaN
  if (Number.isNaN(ms)) return ''
  return ms <= 0 ? 'due' : `${prefix}${formatWholeSeconds(ms, 'ceil')}`
}

const join = (...parts: (string | undefined)[]) => parts.filter(Boolean).join(' ')

/** The chip's leading text (kind and name) and its trailing detail. */
function chipText(item: OpenItem, now: number): { head: string; tail: string } {
  switch (item.kind) {
    case 'externalEvent':
      return {
        head: join('external event', item.name),
        tail: item.noTimeout ? 'no timeout' : countdown('timeout in ', item.fireAt, now),
      }
    case 'activity':
      return {
        head: join('activity', item.name),
        tail: `running ${formatWholeSeconds(Math.max(0, now - Date.parse(item.startedAt)), 'floor')}`,
      }
    case 'childWorkflow':
      return { head: join('child workflow', item.name), tail: item.childInstanceId ?? '' }
    case 'timer':
      return { head: join('timer', item.name), tail: countdown('fires in ', item.fireAt, now) }
    case 'activityRetry':
    case 'childWorkflowRetry':
      return { head: join('retry', item.name), tail: countdown('in ', item.fireAt, now) }
  }
}

function WaitChip(props: {
  item: OpenItem
  now: number
  dim: boolean
  appId: string
  store?: string
}): JSX.Element {
  const { item, now, dim, appId, store } = props
  const { head, tail } = chipText(item, now)
  const href = `#${eventAnchorId(item.index)}`
  const className = `waitchip${dim ? ' dim' : ''}`

  if (item.kind === 'childWorkflow' && item.childInstanceId) {
    // Two links in one chip: the row anchor and the child's detail page.
    const childTo = `/workflows/${appId}/${item.childInstanceId}${
      store ? `?store=${encodeURIComponent(store)}` : ''
    }`
    return (
      <span className={className}>
        <a href={href}>{head}</a>
        {' · '}
        <Link to={childTo}>{item.childInstanceId}</Link>
      </span>
    )
  }

  const title = item.kind === 'timer' ? formatDateTime(item.fireAt) : undefined
  return (
    <a className={className} href={href} title={title}>
      {tail ? `${head} · ${tail}` : head}
    </a>
  )
}

/** The "Waiting on" meta cell: what a Running or Suspended instance is waiting for. */
export function WaitingOn(props: {
  items: OpenItem[]
  status: WorkflowStatus
  now: number
  appId: string
  store?: string
  /** Canonical index of the latest ExecutionSuspended row, for the resume chip's link. */
  suspendedIndex?: number
}): JSX.Element | null {
  const { items, status, now, appId, store, suspendedIndex } = props
  if (status !== 'Running' && status !== 'Suspended') return null
  const suspended = status === 'Suspended'
  const shown = items.slice(0, MAX_CHIPS)
  const extra = items.length - shown.length

  return (
    <div className="m span4 waiting">
      <div className="k">Waiting on</div>
      <div className="v mono">
        {items.length === 0 && !suspended ? (
          <span className="faint">{EMPTY_MESSAGE}</span>
        ) : (
          <span className="waitchips">
            {suspended &&
              (suspendedIndex !== undefined ? (
                <a className="waitchip" href={`#${eventAnchorId(suspendedIndex)}`}>
                  resume
                </a>
              ) : (
                <span className="waitchip">resume</span>
              ))}
            {shown.map((item) => (
              <WaitChip
                key={item.index}
                item={item}
                now={now}
                dim={suspended}
                appId={appId}
                store={store}
              />
            ))}
            {extra > 0 && (
              <a className={`celllink waitmore${suspended ? ' dim' : ''}`} href={`#${eventAnchorId(items[MAX_CHIPS].index)}`}>
                +{extra} more
              </a>
            )}
          </span>
        )}
      </div>
    </div>
  )
}
