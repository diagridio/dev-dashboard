import { describe, it, expect } from 'vitest'
import { buildPairIndex } from './pairing'
import { openItems, buildTimerLabels } from './openItems'
import { formatDateTime } from './wallclock'
import type { WorkflowHistoryEvent } from '../types/workflow'

const T0 = Date.UTC(2026, 5, 28, 10, 0, 0)
const iso = (ms: number) => new Date(T0 + ms).toISOString()

function ev(
  type: string,
  sequenceId: number,
  ms: number,
  extra: Partial<WorkflowHistoryEvent> = {},
): WorkflowHistoryEvent {
  return { type, sequenceId, timestamp: iso(ms), ...extra }
}

const items = (asc: WorkflowHistoryEvent[]) => openItems(asc, buildPairIndex(asc))

describe('openItems', () => {
  it('maps activities and child workflows, in order', () => {
    const asc = [
      ev('ExecutionStarted', 0, 0),
      ev('TaskScheduled', 1, 10, { name: 'A' }),
      ev('SubOrchestrationCreated', 2, 20, { name: 'Child', instanceId: 'c-1' }),
    ]
    expect(items(asc)).toEqual([
      { kind: 'activity', name: 'A', index: 1, startedAt: iso(10) },
      { kind: 'childWorkflow', name: 'Child', index: 2, startedAt: iso(20), childInstanceId: 'c-1' },
    ])
  })

  it('maps timers by origin', () => {
    const asc = [
      ev('TimerCreated', 1, 0, { name: 't', fireAt: iso(5000) }),
      ev('TimerCreated', 2, 1, {
        timerOrigin: { kind: 'createTimer' },
        fireAt: iso(5000),
      }),
      ev('TimerCreated', 3, 2, {
        timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
        fireAt: iso(600000),
      }),
    ]
    const r = items(asc)
    expect(r.map((i) => i.kind)).toEqual(['timer', 'timer', 'externalEvent'])
    expect(r[2]).toMatchObject({ name: 'approve', fireAt: iso(600000) })
    expect(r[2].noTimeout).toBeUndefined()
  })

  it('flags an external event without fireAt as noTimeout', () => {
    const asc = [
      ev('TimerCreated', 1, 0, { timerOrigin: { kind: 'externalEvent', eventName: 'approve' } }),
    ]
    const [item] = items(asc)
    expect(item.noTimeout).toBe(true)
    expect(item.fireAt).toBeUndefined()
  })

  it('names an activity retry from the matching TaskScheduled, or leaves it undefined', () => {
    const asc = [
      ev('TaskScheduled', 1, 0, { name: 'ChargeCard', taskExecutionId: 'x1' }),
      ev('TimerCreated', 2, 5, {
        timerOrigin: { kind: 'activityRetry', taskExecutionId: 'x1' },
        fireAt: iso(1000),
      }),
      ev('TimerCreated', 3, 6, {
        timerOrigin: { kind: 'activityRetry', taskExecutionId: 'nope' },
        fireAt: iso(1000),
      }),
    ]
    const retries = items(asc).filter((i) => i.kind === 'activityRetry')
    expect(retries[0].name).toBe('ChargeCard')
    expect(retries[1].name).toBeUndefined()
  })

  it('names a child retry from the SubOrchestrationCreated with the same instanceId', () => {
    const asc = [
      ev('SubOrchestrationCreated', 1, 0, { name: 'Child', instanceId: 'c-1' }),
      ev('TimerCreated', 2, 5, {
        timerOrigin: { kind: 'childWorkflowRetry', instanceId: 'c-1' },
        fireAt: iso(1000),
      }),
    ]
    const retry = items(asc).find((i) => i.kind === 'childWorkflowRetry')
    expect(retry?.name).toBe('Child')
  })

  it('ignores completed pairs and EventRaised rows', () => {
    const asc = [
      ev('TaskScheduled', 1, 0, { name: 'A' }),
      ev('TaskCompleted', 2, 10, { scheduledId: 1 }),
      ev('EventRaised', 3, 20, { name: 'other' }),
    ]
    expect(items(asc)).toEqual([])
  })

  it('treats a wait the event ended as closed, and its superseded TimerFired as no item', () => {
    const asc = [
      ev('TimerCreated', 1, 0, {
        timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
        fireAt: iso(9000),
      }),
      ev('EventRaised', -1, 20, { name: 'approve' }),
      ev('TimerFired', -1, 9000, { scheduledId: 1 }),
    ]
    const index = buildPairIndex(asc)
    expect(index.get(2)?.endReason).toBe('superseded')
    expect(openItems(asc, index)).toEqual([])
  })
})

describe('buildTimerLabels', () => {
  const waitTimer = (extra: Partial<WorkflowHistoryEvent>) =>
    ev('TimerCreated', 1, 0, {
      timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
      ...extra,
    })

  it('labels an external event with a timeout', () => {
    const e = waitTimer({ fireAt: iso(600000) })
    expect(buildTimerLabels([e]).get(0)).toBe('wait for event approve · timeout 10m 00s')
  })

  it('measures the timeout from the turn\'s OrchestratorStarted, not the TimerCreated stamp', () => {
    const started = ev('OrchestratorStarted', -1, 0)
    const e = ev('TimerCreated', 1, 250, {
      timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
      fireAt: iso(600000),
    })
    expect(buildTimerLabels([started, e]).get(1)).toBe('wait for event approve · timeout 10m 00s')
  })

  it('uses the nearest earlier OrchestratorStarted when there are several turns', () => {
    const asc = [
      ev('OrchestratorStarted', -1, 0),
      ev('OrchestratorStarted', -1, 5000),
      ev('TimerCreated', 1, 5700, {
        timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
        fireAt: iso(5000 + 30000),
      }),
    ]
    expect(buildTimerLabels(asc).get(2)).toBe('wait for event approve · timeout 30s')
  })

  it('falls back to the timer\'s own timestamp when no OrchestratorStarted precedes it', () => {
    const e = waitTimer({ fireAt: iso(600000) })
    const later = ev('OrchestratorStarted', -1, 1000)
    expect(buildTimerLabels([e, later]).get(0)).toBe('wait for event approve · timeout 10m 00s')
  })

  it('labels an external event without a timeout', () => {
    const e = waitTimer({})
    expect(buildTimerLabels([e]).get(0)).toBe('wait for event approve · no timeout')
  })

  it('labels an activity retry, with and without a match', () => {
    const sched = ev('TaskScheduled', 0, 0, { name: 'ChargeCard', taskExecutionId: 'x1' })
    const hit = ev('TimerCreated', 1, 1, {
      timerOrigin: { kind: 'activityRetry', taskExecutionId: 'x1' },
      fireAt: iso(1000),
    })
    const miss = ev('TimerCreated', 2, 1, {
      timerOrigin: { kind: 'activityRetry', taskExecutionId: 'zz' },
      fireAt: iso(1000),
    })
    const labels = buildTimerLabels([sched, hit, miss])
    expect(labels.get(1)).toBe('retry ChargeCard')
    expect(labels.get(2)).toBe('retry')
  })

  it('names a retry after the first activity with its taskExecutionId, even when that one has no name', () => {
    const asc = [
      ev('TaskScheduled', 0, 0, { taskExecutionId: 'te-1' }),
      ev('TaskScheduled', 1, 10, { name: 'Late', taskExecutionId: 'te-1' }),
      ev('TimerCreated', 2, 20, { timerOrigin: { kind: 'activityRetry', taskExecutionId: 'te-1' }, fireAt: iso(1000) }),
    ]
    expect(buildTimerLabels(asc).get(2)).toBe('retry')
  })

  it('labels a plain timer with its fire time', () => {
    const e = ev('TimerCreated', 1, 0, { fireAt: iso(5000) })
    expect(buildTimerLabels([e]).get(0)).toBe(`fires at ${formatDateTime(iso(5000))}`)
  })

  it('has no entry for non-timer events', () => {
    const e = ev('TaskScheduled', 1, 0, { name: 'A' })
    expect(buildTimerLabels([e]).has(0)).toBe(false)
  })

  it('labels every timer in a multi-turn history with retries', () => {
    const asc = [
      ev('OrchestratorStarted', -1, 0),
      ev('TaskScheduled', 0, 10, { name: 'ChargeCard', taskExecutionId: 'te-1' }),
      ev('TaskScheduled', 1, 20, { name: 'Ship', taskExecutionId: 'te-2' }),
      ev('OrchestratorStarted', -1, 5000),
      ev('TimerCreated', 2, 5250, {
        timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
        fireAt: iso(5000 + 30000),
      }),
      ev('TimerCreated', 3, 5260, {
        timerOrigin: { kind: 'activityRetry', taskExecutionId: 'te-1' },
        fireAt: iso(9000),
      }),
      ev('TimerCreated', 4, 5270, {
        timerOrigin: { kind: 'activityRetry', taskExecutionId: 'te-2' },
        fireAt: iso(9000),
      }),
      ev('TimerCreated', 5, 5280, { fireAt: iso(60000) }),
    ]
    expect(buildTimerLabels(asc)).toEqual(
      new Map([
        [4, 'wait for event approve · timeout 30s'],
        [5, 'retry ChargeCard'],
        [6, 'retry Ship'],
        [7, `fires at ${formatDateTime(iso(60000))}`],
      ]),
    )
  })
})
