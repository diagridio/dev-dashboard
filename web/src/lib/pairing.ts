import type { WorkflowHistoryEvent } from '../types/workflow'

const START_TYPES = new Set(['TaskScheduled', 'TimerCreated', 'SubOrchestrationCreated'])
const END_TYPES = new Set([
  'TaskCompleted',
  'TaskFailed',
  'TimerFired',
  'SubOrchestrationCompleted',
  'SubOrchestrationFailed',
])

export type PairRole = 'start' | 'end'

export interface PairInfo {
  /** The shared pairing id: the start event's EventId (sequenceId). */
  pairId: number
  role: PairRole
  /** Canonical index of the counterpart row, or null if unmatched (running / orphan). */
  partnerIndex: number | null
  /** Elapsed ms (end - start); set only on matched 'end' rows, else null. */
  durationMs: number | null
  /** End rows of external-event waits only. */
  endReason?: 'event' | 'timeout' | 'superseded'
}

function isExternalEventWait(event: WorkflowHistoryEvent): boolean {
  return event.type === 'TimerCreated' && event.timerOrigin?.kind === 'externalEvent'
}

function elapsedMs(start: WorkflowHistoryEvent, end: WorkflowHistoryEvent): number | null {
  const s = Date.parse(start.timestamp)
  const e = Date.parse(end.timestamp)
  return Number.isNaN(s) || Number.isNaN(e) || e < s ? null : e - s
}

/**
 * Pair external-event waits (TimerCreated with timerOrigin.kind 'externalEvent')
 * with the event that ends them, walking the history in engine order. The engine
 * stamps TimerCreated when it applies a turn's actions, but EventRaised carries the
 * time the event was raised, so an event raised during the waiting turn is stored
 * after its wait yet stamped before it; only the stored order matches the SDK.
 * Like the SDK, an EventRaised ends the oldest open wait for its name (names match
 * case-insensitively). A TimerFired for a still-open wait is a timeout; one for a
 * wait the event already ended is superseded. Writes into `result`, keyed by index
 * in `ascending`.
 */
function pairExternalEventWaits(
  ascending: WorkflowHistoryEvent[],
  engineOrder: WorkflowHistoryEvent[],
  result: Map<number, PairInfo>,
): void {
  const position = new Map<WorkflowHistoryEvent, number>()
  ascending.forEach((event, index) => position.set(event, index))

  const openWaits = new Map<string, WorkflowHistoryEvent[]>() // upper-cased name -> FIFO of open waits
  const waitById = new Map<number, WorkflowHistoryEvent>() // sequenceId -> latest wait with that id

  const pair = (wait: WorkflowHistoryEvent, end: WorkflowHistoryEvent, endReason: 'event' | 'timeout') => {
    const startIndex = position.get(wait)
    const endIndex = position.get(end)
    if (startIndex === undefined || endIndex === undefined) return
    const pairId = wait.sequenceId
    result.set(startIndex, { pairId, role: 'start', partnerIndex: endIndex, durationMs: null })
    result.set(endIndex, { pairId, role: 'end', partnerIndex: startIndex, durationMs: elapsedMs(wait, end), endReason })
  }

  for (const event of engineOrder) {
    if (isExternalEventWait(event)) {
      const key = (event.timerOrigin?.eventName ?? '').toUpperCase()
      const queue = openWaits.get(key) ?? []
      queue.push(event)
      openWaits.set(key, queue)
      waitById.set(event.sequenceId, event)
    } else if (START_TYPES.has(event.type)) {
      // sequenceIds restart per episode: a later start that reuses a wait's id owns
      // that id from here on, so its TimerFired must not reach the old wait.
      waitById.delete(event.sequenceId)
    } else if (event.type === 'EventRaised') {
      const wait = openWaits.get((event.name ?? '').toUpperCase())?.shift()
      if (wait) pair(wait, event, 'event')
    } else if (event.type === 'TimerFired' && event.scheduledId !== undefined) {
      const wait = waitById.get(event.scheduledId)
      if (!wait) continue
      const queue = openWaits.get((wait.timerOrigin?.eventName ?? '').toUpperCase()) ?? []
      const queued = queue.indexOf(wait)
      if (queued >= 0) {
        queue.splice(queued, 1)
        pair(wait, event, 'timeout')
      } else {
        const index = position.get(event)
        if (index !== undefined) {
          result.set(index, {
            pairId: event.scheduledId,
            role: 'end',
            partnerIndex: null,
            durationMs: null,
            endReason: 'superseded',
          })
        }
      }
    }
  }
}

/**
 * Match start events (TaskScheduled / TimerCreated / SubOrchestrationCreated) to
 * their completion events by the durabletask back-reference (completion.scheduledId
 * == start.sequenceId). Uses a per-id open/close pass rather than a global id map
 * because sequenceId is not globally unique across replays/episodes: an id is only
 * ever reused after its previous use has completed, so a stack of open starts per id
 * matches each completion to the correct (most recent still-open) start.
 *
 * External-event waits are paired first, in engine order (see
 * pairExternalEventWaits); this id pass skips them and any row already paired.
 * An external-event wait that is still open ends up as a start with no partner.
 *
 * `ascending` MUST be the canonical ascending order (from sortHistoryForDisplay);
 * the returned map is keyed by each event's index in that array. `engineOrder` is
 * the history as the API returned it, holding the same event objects.
 */
export function buildPairIndex(
  ascending: WorkflowHistoryEvent[],
  engineOrder: WorkflowHistoryEvent[] = ascending,
): Map<number, PairInfo> {
  const result = new Map<number, PairInfo>()
  const open = new Map<number, number[]>() // pairId -> stack of open start indices

  pairExternalEventWaits(ascending, engineOrder, result)

  ascending.forEach((event, index) => {
    if (result.has(index)) return
    if (isExternalEventWait(event)) {
      // Still open: the external-event pass found nothing that ends it.
      result.set(index, { pairId: event.sequenceId, role: 'start', partnerIndex: null, durationMs: null })
      return
    }
    if (START_TYPES.has(event.type) && event.sequenceId >= 0) {
      const stack = open.get(event.sequenceId) ?? []
      stack.push(index)
      open.set(event.sequenceId, stack)
      return
    }
    if (END_TYPES.has(event.type) && event.scheduledId !== undefined) {
      const pairId = event.scheduledId
      const stack = open.get(pairId)
      const startIndex = stack && stack.length > 0 ? stack.pop()! : null
      if (startIndex === null) {
        // Orphan completion: no matching start in this history.
        result.set(index, { pairId, role: 'end', partnerIndex: null, durationMs: null })
        return
      }
      const durationMs = elapsedMs(ascending[startIndex], event)
      result.set(startIndex, { pairId, role: 'start', partnerIndex: index, durationMs: null })
      result.set(index, { pairId, role: 'end', partnerIndex: startIndex, durationMs })
    }
  })

  // Any start still on a stack never completed -> running / unmatched.
  for (const [pairId, stack] of open) {
    for (const startIndex of stack) {
      result.set(startIndex, { pairId, role: 'start', partnerIndex: null, durationMs: null })
    }
  }

  return result
}
