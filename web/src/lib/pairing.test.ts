import { describe, it, expect } from 'vitest'
import { buildPairIndex } from './pairing'
import { sortHistoryForDisplay } from './eventOrder'
import type { WorkflowHistoryEvent } from '../types/workflow'

function ev(
  type: string,
  sequenceId: number,
  ms: number,
  scheduledId?: number,
): WorkflowHistoryEvent {
  return {
    type,
    sequenceId,
    timestamp: new Date(Date.UTC(2026, 5, 28, 10, 0, 0, ms)).toISOString(),
    ...(scheduledId !== undefined ? { scheduledId } : {}),
  }
}

function wait(seq: number, ms: number, name: string): WorkflowHistoryEvent {
  return {
    ...ev('TimerCreated', seq, ms),
    timerOrigin: { kind: 'externalEvent', eventName: name },
  }
}

function raised(seq: number, ms: number, name: string): WorkflowHistoryEvent {
  return { ...ev('EventRaised', seq, ms), name }
}

describe('buildPairIndex', () => {
  it('pairs a scheduled activity with its completion by scheduledId', () => {
    // ascending canonical order: [ExecutionStarted, TaskScheduled#1, TaskCompleted->1]
    const asc = [
      ev('ExecutionStarted', 0, 0),
      ev('TaskScheduled', 1, 100),
      ev('TaskCompleted', 2, 440, 1),
    ]
    const idx = buildPairIndex(asc)
    expect(idx.get(1)).toEqual({ pairId: 1, role: 'start', partnerIndex: 2, durationMs: null })
    expect(idx.get(2)).toEqual({ pairId: 1, role: 'end', partnerIndex: 1, durationMs: 340 })
    expect(idx.has(0)).toBe(false) // ExecutionStarted is not part of a pair
  })

  it('pairs across fan-out/fan-in interleaving (completions out of schedule order)', () => {
    const asc = [
      ev('TaskScheduled', 1, 10), // index 0
      ev('TaskScheduled', 2, 20), // index 1
      ev('TaskCompleted', 3, 60, 2), // index 2 -> pairs with index 1
      ev('TaskCompleted', 4, 90, 1), // index 3 -> pairs with index 0
    ]
    const idx = buildPairIndex(asc)
    expect(idx.get(0)?.partnerIndex).toBe(3)
    expect(idx.get(1)?.partnerIndex).toBe(2)
    expect(idx.get(2)).toMatchObject({ pairId: 2, role: 'end', partnerIndex: 1 })
    expect(idx.get(3)).toMatchObject({ pairId: 1, role: 'end', partnerIndex: 0 })
  })

  it('marks a still-running scheduled activity as an unmatched start', () => {
    const asc = [ev('TaskScheduled', 1, 10)]
    const idx = buildPairIndex(asc)
    expect(idx.get(0)).toEqual({ pairId: 1, role: 'start', partnerIndex: null, durationMs: null })
  })

  it('marks an orphan completion (no matching start) as an unmatched end', () => {
    const asc = [ev('TaskCompleted', 9, 50, 7)]
    const idx = buildPairIndex(asc)
    expect(idx.get(0)).toEqual({ pairId: 7, role: 'end', partnerIndex: null, durationMs: null })
  })

  it('pairs timers via TimerCreated EventId <- TimerFired scheduledId', () => {
    const asc = [
      ev('TimerCreated', 5, 0), // index 0, EventId 5
      ev('TimerFired', 6, 200, 5), // index 1, scheduledId 5
    ]
    const idx = buildPairIndex(asc)
    expect(idx.get(0)?.role).toBe('start')
    expect(idx.get(0)?.partnerIndex).toBe(1)
    expect(idx.get(1)).toMatchObject({ pairId: 5, role: 'end', partnerIndex: 0, durationMs: 200 })
  })

  it('pairs sub-orchestration create/completed and create/failed', () => {
    const asc = [
      ev('SubOrchestrationCreated', 2, 0), // index 0
      ev('SubOrchestrationCompleted', 3, 500, 2), // index 1
      ev('SubOrchestrationCreated', 4, 10), // index 2
      ev('SubOrchestrationFailed', 5, 800, 4), // index 3
    ]
    const idx = buildPairIndex(asc)
    expect(idx.get(0)?.partnerIndex).toBe(1)
    expect(idx.get(1)).toMatchObject({ role: 'end', partnerIndex: 0 })
    expect(idx.get(2)?.partnerIndex).toBe(3)
    expect(idx.get(3)).toMatchObject({ role: 'end', partnerIndex: 2 })
  })

  it('ignores start events with the sentinel sequenceId -1', () => {
    const asc = [ev('OrchestratorStarted', -1, 0)]
    const idx = buildPairIndex(asc)
    expect(idx.size).toBe(0)
  })

  it('yields null duration when the completion predates its start (bad clock)', () => {
    const asc = [
      ev('TaskScheduled', 1, 500), // index 0
      ev('TaskCompleted', 2, 100, 1), // index 1, earlier ms
    ]
    const idx = buildPairIndex(asc)
    expect(idx.get(1)?.durationMs).toBeNull()
  })

  describe('external-event waits', () => {
    it('pairs an external-event wait with the EventRaised that ends it', () => {
      const asc = [wait(3, 100, 'approve'), raised(-1, 400, 'approve')]
      const idx = buildPairIndex(asc)
      expect(idx.get(0)).toEqual({ pairId: 3, role: 'start', partnerIndex: 1, durationMs: null })
      expect(idx.get(1)).toEqual({
        pairId: 3,
        role: 'end',
        partnerIndex: 0,
        durationMs: 300,
        endReason: 'event',
      })
    })

    it('pairs by engine order when EventRaised is stamped before its wait', () => {
      const engine = [wait(3, 500, 'approve'), raised(-1, 450, 'approve')]
      const asc = sortHistoryForDisplay(engine)
      const w = asc.indexOf(engine[0])
      const r = asc.indexOf(engine[1])
      expect(r).toBeLessThan(w) // the raised row sorts first
      const idx = buildPairIndex(asc, engine)
      expect(idx.get(w)).toEqual({ pairId: 3, role: 'start', partnerIndex: r, durationMs: null })
      expect(idx.get(r)).toEqual({
        pairId: 3,
        role: 'end',
        partnerIndex: w,
        durationMs: null,
        endReason: 'event',
      })
    })

    it('matches event names case-insensitively', () => {
      const asc = [wait(3, 100, 'Approve'), raised(-1, 200, 'APPROVE')]
      const idx = buildPairIndex(asc)
      expect(idx.get(0)).toMatchObject({ role: 'start', partnerIndex: 1 })
      expect(idx.get(1)).toMatchObject({
        pairId: 3,
        role: 'end',
        partnerIndex: 0,
        endReason: 'event',
      })
    })

    it('ends the oldest of two same-name waits first', () => {
      const engine = [wait(3, 100, 'approve'), wait(4, 110, 'approve'), raised(-1, 200, 'approve')]
      const idx = buildPairIndex(engine)
      expect(idx.get(0)).toEqual({ pairId: 3, role: 'start', partnerIndex: 2, durationMs: null })
      expect(idx.get(2)).toMatchObject({
        pairId: 3,
        role: 'end',
        partnerIndex: 0,
        endReason: 'event',
      })
      expect(idx.get(1)).toEqual({ pairId: 4, role: 'start', partnerIndex: null, durationMs: null })
    })

    it('leaves an EventRaised with no open wait unpaired', () => {
      const engine = [raised(-1, 100, 'approve'), wait(3, 200, 'approve')]
      const idx = buildPairIndex(engine)
      expect(idx.has(0)).toBe(false)
      expect(idx.get(1)).toEqual({ pairId: 3, role: 'start', partnerIndex: null, durationMs: null })
    })

    it('treats TimerFired of a still-open wait as a timeout', () => {
      const asc = [wait(3, 100, 'approve'), ev('TimerFired', 4, 1100, 3)]
      const idx = buildPairIndex(asc)
      expect(idx.get(0)).toEqual({ pairId: 3, role: 'start', partnerIndex: 1, durationMs: null })
      expect(idx.get(1)).toEqual({
        pairId: 3,
        role: 'end',
        partnerIndex: 0,
        durationMs: 1000,
        endReason: 'timeout',
      })
    })

    it('marks TimerFired after the event already ended the wait as superseded', () => {
      const asc = [
        wait(3, 100, 'approve'),
        raised(-1, 400, 'approve'),
        ev('TimerFired', 4, 1100, 3),
      ]
      const idx = buildPairIndex(asc)
      expect(idx.get(0)).toEqual({ pairId: 3, role: 'start', partnerIndex: 1, durationMs: null })
      expect(idx.get(1)).toMatchObject({
        pairId: 3,
        role: 'end',
        partnerIndex: 0,
        endReason: 'event',
      })
      expect(idx.get(2)).toEqual({
        pairId: 3,
        role: 'end',
        partnerIndex: null,
        durationMs: null,
        endReason: 'superseded',
      })
    })

    it('still pairs a plain TimerCreated with no origin with its TimerFired by id', () => {
      const asc = [ev('TimerCreated', 5, 0), ev('TimerFired', 6, 200, 5)]
      const idx = buildPairIndex(asc)
      expect(idx.get(0)).toEqual({ pairId: 5, role: 'start', partnerIndex: 1, durationMs: null })
      expect(idx.get(1)).toEqual({ pairId: 5, role: 'end', partnerIndex: 0, durationMs: 200 })
    })

    it('forgets a wait id once a later plain TimerCreated reuses it', () => {
      const asc = [
        wait(3, 100, 'approve'),
        raised(-1, 400, 'approve'),
        ev('TimerFired', 4, 1100, 3),
        ev('TimerCreated', 3, 1200),
        ev('TimerFired', 5, 1500, 3),
      ]
      const idx = buildPairIndex(asc)
      expect(idx.get(2)).toEqual({
        pairId: 3,
        role: 'end',
        partnerIndex: null,
        durationMs: null,
        endReason: 'superseded',
      })
      expect(idx.get(3)).toEqual({ pairId: 3, role: 'start', partnerIndex: 4, durationMs: null })
      expect(idx.get(4)).toEqual({ pairId: 3, role: 'end', partnerIndex: 3, durationMs: 300 })
    })
  })

  describe('edge cases', () => {
    it('lets a second same-name wait take the event after the first timed out', () => {
      const asc = [
        wait(3, 0, 'approve'), // 0
        wait(4, 10, 'approve'), // 1
        ev('TimerFired', 5, 100, 3), // 2: waitA's own timer wins
        raised(6, 200, 'approve'), // 3
      ]
      const idx = buildPairIndex(asc)
      expect(idx.get(0)).toMatchObject({ role: 'start', partnerIndex: 2 })
      expect(idx.get(2)).toMatchObject({ role: 'end', partnerIndex: 0, endReason: 'timeout' })
      expect(idx.get(1)).toMatchObject({ role: 'start', partnerIndex: 3 })
      expect(idx.get(3)).toMatchObject({ role: 'end', partnerIndex: 1, endReason: 'event' })
    })

    it('leaves only the wait open among ID-paired rows', () => {
      const asc = [
        ev('TaskScheduled', 1, 0), // 0
        ev('TaskCompleted', 2, 10, 1), // 1
        ev('TimerCreated', 2, 20), // 2: plain timer, id 2 reused after the activity's completion
        ev('TimerFired', 3, 30, 2), // 3
        wait(3, 40, 'approve'), // 4
      ]
      const idx = buildPairIndex(asc)
      const open = [...idx.entries()].filter(([, p]) => p.role === 'start' && p.partnerIndex === null)
      expect(open.map(([i]) => i)).toEqual([4])
    })

    it('pairs a nameless EventRaised with a nameless wait', () => {
      const nameless: WorkflowHistoryEvent = { ...ev('TimerCreated', 3, 0), timerOrigin: { kind: 'externalEvent' } }
      const event = ev('EventRaised', 4, 100)
      const idx = buildPairIndex([nameless, event])
      expect(idx.get(0)).toMatchObject({ role: 'start', partnerIndex: 1 })
      expect(idx.get(1)).toMatchObject({ role: 'end', partnerIndex: 0, endReason: 'event' })
    })
  })
})
