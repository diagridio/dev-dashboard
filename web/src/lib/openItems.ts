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

interface RetryNames {
  byTaskExecutionId: Map<string, string | undefined>
  byInstanceId: Map<string, string | undefined>
}

/** Names of retried activities and child workflows, built once per history. The first match wins. */
function retryNames(ascending: WorkflowHistoryEvent[]): RetryNames {
  const byTaskExecutionId = new Map<string, string | undefined>()
  const byInstanceId = new Map<string, string | undefined>()
  for (const e of ascending) {
    if (e.type === 'TaskScheduled' && e.taskExecutionId && !byTaskExecutionId.has(e.taskExecutionId)) {
      byTaskExecutionId.set(e.taskExecutionId, e.name)
    } else if (e.type === 'SubOrchestrationCreated' && e.instanceId && !byInstanceId.has(e.instanceId)) {
      byInstanceId.set(e.instanceId, e.name)
    }
  }
  return { byTaskExecutionId, byInstanceId }
}

function retriedName(event: WorkflowHistoryEvent, names: RetryNames): string | undefined {
  const origin = event.timerOrigin
  if (origin?.kind === 'activityRetry' && origin.taskExecutionId) {
    return names.byTaskExecutionId.get(origin.taskExecutionId)
  }
  if (origin?.kind === 'childWorkflowRetry' && origin.instanceId) {
    return names.byInstanceId.get(origin.instanceId)
  }
  return undefined
}

/** Start rows with no completion yet (superseded timer ends are not start rows, so never open). */
export function openItems(
  ascending: WorkflowHistoryEvent[],
  pairIndex: Map<number, PairInfo>,
): OpenItem[] {
  const items: OpenItem[] = []
  const names = retryNames(ascending)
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
        item.name = retriedName(event, names)
        if (event.fireAt) item.fireAt = event.fireAt
      }
      items.push(item)
    }
  })
  return items
}

/** The label for one TimerCreated, given when its turn started; null when it has none. */
function labelFor(event: WorkflowHistoryEvent, turnStart: string, names: RetryNames): string | null {
  const origin = event.timerOrigin
  const kind = origin?.kind ?? 'createTimer'
  if (kind === 'externalEvent') {
    const name = origin?.eventName ?? event.name
    const head = name ? `wait for event ${name}` : 'wait for event'
    if (!event.fireAt) return `${head} · no timeout`
    const ms = Date.parse(event.fireAt) - Date.parse(turnStart)
    return `${head} · timeout ${formatWholeSeconds(ms, 'round')}`
  }
  if (kind === 'activityRetry' || kind === 'childWorkflowRetry') {
    const name = retriedName(event, names)
    return name ? `retry ${name}` : 'retry'
  }
  const at = formatDateTime(event.fireAt)
  return at ? `fires at ${at}` : null
}

/**
 * Human labels for every TimerCreated row, keyed by index in `ascending`, built in
 * one pass so the page doesn't recompute them on every tick. durabletask sets a
 * timer's fireAt from its turn's OrchestratorStarted time but stamps TimerCreated a
 * little later, so a timeout is measured from the latest OrchestratorStarted before
 * the timer, or from the timer's own timestamp when there is none.
 */
export function buildTimerLabels(ascending: WorkflowHistoryEvent[]): Map<number, string> {
  const labels = new Map<number, string>()
  const names = retryNames(ascending)
  let turnStart: string | undefined
  ascending.forEach((event, index) => {
    if (event.type === 'OrchestratorStarted') {
      turnStart = event.timestamp
      return
    }
    if (event.type !== 'TimerCreated') return
    const label = labelFor(event, turnStart ?? event.timestamp, names)
    if (label !== null) labels.set(index, label)
  })
  return labels
}
