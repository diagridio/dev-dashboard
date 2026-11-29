import type { WorkflowHistoryEvent } from '../types/workflow'
import type { PairInfo } from './pairing'
import { formatDateTime, formatWholeSeconds } from './wallclock'

export type OpenItemKind =
  | 'activity'
  | 'childWorkflow'
  | 'timer'
  | 'externalEvent'
  | 'activityRetry'
  | 'childWorkflowRetry'

export interface OpenItem {
  kind: OpenItemKind
  name?: string // activity/child/timer/event name; for retries, the retried activity/child name
  index: number // canonical (ascending) index, for #event-<n>
  startedAt: string // the start event's timestamp
  fireAt?: string // timers, retries, and external events with a timeout
  noTimeout?: boolean // external event whose fireAt was the sentinel (fireAt absent)
  childInstanceId?: string // childWorkflow
}

function retriedName(event: WorkflowHistoryEvent, ascending: WorkflowHistoryEvent[]): string | undefined {
  const origin = event.timerOrigin
  if (origin?.kind === 'activityRetry' && origin.taskExecutionId) {
    return ascending.find(
      (e) => e.type === 'TaskScheduled' && e.taskExecutionId === origin.taskExecutionId,
    )?.name
  }
  if (origin?.kind === 'childWorkflowRetry' && origin.instanceId) {
    return ascending.find(
      (e) => e.type === 'SubOrchestrationCreated' && e.instanceId === origin.instanceId,
    )?.name
  }
  return undefined
}

/** Start rows with no completion yet (superseded timer ends are not start rows, so never open). */
export function openItems(
  ascending: WorkflowHistoryEvent[],
  pairIndex: Map<number, PairInfo>,
): OpenItem[] {
  const items: OpenItem[] = []
  ascending.forEach((event, index) => {
    const info = pairIndex.get(index)
    if (!info || info.role !== 'start' || info.partnerIndex !== null) return
    const base = { index, startedAt: event.timestamp }
    if (event.type === 'TaskScheduled') {
      items.push({ ...base, kind: 'activity', name: event.name })
    } else if (event.type === 'SubOrchestrationCreated') {
      items.push({ ...base, kind: 'childWorkflow', name: event.name, childInstanceId: event.instanceId })
    } else if (event.type === 'TimerCreated') {
      const kind = event.timerOrigin?.kind ?? 'createTimer'
      const item: OpenItem = { ...base, kind: kind === 'createTimer' ? 'timer' : kind }
      if (kind === 'externalEvent') {
        item.name = event.timerOrigin?.eventName ?? event.name
        if (event.fireAt) item.fireAt = event.fireAt
        else item.noTimeout = true
      } else if (kind === 'createTimer') {
        item.name = event.name
        if (event.fireAt) item.fireAt = event.fireAt
      } else {
        item.name = retriedName(event, ascending)
        if (event.fireAt) item.fireAt = event.fireAt
      }
      items.push(item)
    }
  })
  return items
}

/**
 * When the turn that created `event` started. durabletask sets a timer's fireAt
 * from the turn's OrchestratorStarted time, but stamps TimerCreated a little later,
 * so the timeout is measured from the nearest OrchestratorStarted at or before the
 * event. Falls back to the event's own timestamp.
 */
function turnStart(event: WorkflowHistoryEvent, ascending: WorkflowHistoryEvent[]): string {
  const at = ascending.indexOf(event)
  if (at >= 0) {
    for (let i = at - 1; i >= 0; i--) {
      if (ascending[i].type === 'OrchestratorStarted') return ascending[i].timestamp
    }
    return event.timestamp
  }
  const ts = Date.parse(event.timestamp)
  let best: string | undefined
  for (const e of ascending) {
    if (e.type !== 'OrchestratorStarted') continue
    const t = Date.parse(e.timestamp)
    if (t <= ts && (best === undefined || t >= Date.parse(best))) best = e.timestamp
  }
  return best ?? event.timestamp
}

/** Human label for a TimerCreated row, or null for any other event. */
export function timerLabel(
  event: WorkflowHistoryEvent,
  ascending: WorkflowHistoryEvent[],
): string | null {
  if (event.type !== 'TimerCreated') return null
  const origin = event.timerOrigin
  const kind = origin?.kind ?? 'createTimer'
  if (kind === 'externalEvent') {
    const name = origin?.eventName ?? event.name
    const head = name ? `wait for event ${name}` : 'wait for event'
    if (!event.fireAt) return `${head} · no timeout`
    const ms = Date.parse(event.fireAt) - Date.parse(turnStart(event, ascending))
    return `${head} · timeout ${formatWholeSeconds(ms, 'round')}`
  }
  if (kind === 'activityRetry' || kind === 'childWorkflowRetry') {
    const name = retriedName(event, ascending)
    return name ? `retry ${name}` : 'retry'
  }
  const at = formatDateTime(event.fireAt)
  return at ? `fires at ${at}` : null
}
