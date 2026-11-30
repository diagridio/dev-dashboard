import { render, screen, waitFor, act, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createMemoryRouter, RouterProvider } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import { server } from '../test/setup'
import { QueryProvider, makeQueryClient } from '../lib/query'
import { RefreshProvider } from '../lib/refresh'
import { WorkflowDetail, EventRow } from './WorkflowDetail'
import type { WorkflowHistoryEvent } from '../types/workflow'
import { ToastProvider, type ToastHandle } from '../lib/toast'
import { formatDateTime } from '../lib/wallclock'

function renderDetail(client?: QueryClient, entry = '/workflows/order/abc', withToastProvider = false) {
  // Always use a fresh client to avoid cross-test cache pollution
  const qc = client ?? makeQueryClient()
  const router = createMemoryRouter(
    [{ path: '/workflows/:appId/:instanceId', element: <WorkflowDetail /> }],
    { initialEntries: [entry], future: { v7_relativeSplatPath: true } },
  )
  const routerNode = <RouterProvider router={router} future={{ v7_startTransition: true }} />
  return render(
    <QueryProvider client={qc}>
      <RefreshProvider>
        {withToastProvider ? <ToastProvider>{routerNode}</ToastProvider> : routerNode}
      </RefreshProvider>
    </QueryProvider>,
  )
}

describe('WorkflowDetail', () => {
  // Default: the workflow's app ("order") is currently running. Individual
  // tests override /api/apps to exercise the not-running path.
  beforeEach(() => {
    server.use(
      http.get('/api/apps', () => HttpResponse.json([{ appId: 'order', health: 'healthy' }])),
    )
  })

  it('renders data-reference card for envelope input and event output', async () => {
    const env = (k: string) =>
      JSON.stringify({ $daprRef: { v: 1, store: 'blobs', key: k, size: 2048, sha256: 'a'.repeat(64) } })
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          input: env('in/1'),
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'OrderWorkflow' },
            { sequenceId: 1, timestamp: '2026-06-26T10:00:01Z', type: 'TaskCompleted', name: 'Charge', output: env('out/1') },
            { sequenceId: 2, timestamp: '2026-06-26T10:00:02Z', type: 'TaskCompleted', name: 'Ship', output: '{"plain":true}' },
          ],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getAllByText('Stored in binary store')).toHaveLength(2))
    expect(screen.getByText(/"plain"/)).toBeInTheDocument()
  })

  // -------------------------------------------------------------------------
  // Basic rendering
  // -------------------------------------------------------------------------
  it('renders header, input and history', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          input: '{"id":1}',
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'OrderWorkflow' },
            { sequenceId: 1, timestamp: '2026-06-26T10:00:01Z', type: 'TaskScheduled', name: 'Charge' },
          ],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getAllByText('OrderWorkflow').length).toBeGreaterThan(0))
    expect(screen.getByText('RUNNING')).toBeInTheDocument()
    expect(screen.getByText('ExecutionStarted')).toBeInTheDocument()
    expect(screen.getByText('Charge')).toBeInTheDocument()
  })

  // -------------------------------------------------------------------------
  // Document title
  // -------------------------------------------------------------------------
  it('sets the document title to Workflow — <instanceId>', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          input: '{"id":1}',
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(document.title).toBe('Workflow — abc | Diagrid Dev Dashboard'))
  })

  // -------------------------------------------------------------------------
  // App ID deeplink + breadcrumbs
  // -------------------------------------------------------------------------
  it('App ID in the metagrid links to the app detail page', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())
    const link = screen.getByRole('link', { name: 'order' })
    expect(link).toHaveAttribute('href', '/apps/order')
  })

  it('App ID is plain text with a "not running" led when the app is not running', async () => {
    server.use(
      // No running apps — "order" is not running.
      http.get('/api/apps', () => HttpResponse.json([])),
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    // The "not running" led appears next to the App ID.
    await waitFor(() => expect(screen.getByRole('img', { name: 'not running' })).toBeInTheDocument())
    // The App ID is NOT a link to the (non-existent) running app.
    expect(screen.queryByRole('link', { name: 'order' })).not.toBeInTheDocument()
    // The App ID value is still shown as text.
    expect(screen.getByText('order')).toBeInTheDocument()
  })

  it('breadcrumbs do not contain the appId segment', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    const { container } = renderDetail()
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())
    const crumbs = container.querySelector('.crumbs') as HTMLElement
    // appId 'order' must not appear as a crumb (instanceId 'abc' is the only cur segment)
    expect(crumbs.textContent).not.toContain('order')
    expect((crumbs.querySelector('.cur') as HTMLElement).textContent).toBe('abc')
  })

  // -------------------------------------------------------------------------
  // StatusPill + elapsed clock
  // -------------------------------------------------------------------------
  it('shows StatusPill with RUNNING and elapsed clock for a running workflow', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())
    // StatusPill has the correct pill class
    const pill = screen.getByText('RUNNING')
    expect(pill.className).toContain('s-run')
    // Elapsed clock is rendered
    const clock = screen.getByLabelText('elapsed time')
    expect(clock).toBeInTheDocument()
    expect(clock.className).toContain('clock')
    expect(clock.className).not.toContain('stopped')
  })

  it('shows .clock.stopped for a completed workflow', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:30Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('COMPLETED')).toBeInTheDocument())
    const clock = screen.getByLabelText('elapsed time')
    expect(clock.className).toContain('stopped')
  })

  it('clock renders in M:SS.t format (tenths of a second, no zero-padded minutes)', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00.000Z',
          lastUpdatedAt: '2026-06-26T10:00:30.500Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('COMPLETED')).toBeInTheDocument())
    const clock = screen.getByLabelText('elapsed time')
    // Should render "0:30.5" — M:SS.t format
    expect(clock.textContent).toMatch(/\d+:\d{2}\.\d/)
    expect(clock.textContent).toContain('0:30.5')
  })

  // -------------------------------------------------------------------------
  // Metagrid fields
  // -------------------------------------------------------------------------
  it('renders metagrid with instance ID, app ID, replays and events count', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc-full-instance-id',
          name: 'MyWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 3,
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'MyWorkflow' },
          ],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())

    // Instance ID label in metagrid
    expect(screen.getByText('Instance ID')).toBeInTheDocument()
    // App ID label
    expect(screen.getByText('App ID')).toBeInTheDocument()
    // Replays label + value
    expect(screen.getByText('Replays')).toBeInTheDocument()
    expect(screen.getByText('3')).toBeInTheDocument()
    // Events count
    expect(screen.getByText('Events')).toBeInTheDocument()
    expect(screen.getByText('1')).toBeInTheDocument()
  })

  // -------------------------------------------------------------------------
  // Input / Output rendered as highlighted JSON (pre.json with token classes)
  // -------------------------------------------------------------------------
  it('renders input as pre.json with highlighted JSON token classes', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          input: '{"orderId":"ORD-1"}',
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())

    // pre.json element should be present
    const pres = document.querySelectorAll('pre.json')
    expect(pres.length).toBeGreaterThan(0)

    // Token classes should be present inside the pre
    const inputPre = pres[0]
    expect(inputPre.querySelector('.k')).not.toBeNull()
    expect(inputPre.querySelector('.s')).not.toBeNull()
  })

  it('renders output as pre.json with highlighted JSON when workflow is terminal', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:10Z',
          replayCount: 0,
          output: '{"result":"ok"}',
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('COMPLETED')).toBeInTheDocument())

    const pres = document.querySelectorAll('pre.json')
    // Should have output pre.json (no input pre since input is absent)
    expect(pres.length).toBeGreaterThan(0)
    const outputPre = pres[0]
    expect(outputPre.querySelector('.k')).not.toBeNull()
  })

  it('each payload has exactly one copy button', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:10Z',
          replayCount: 0,
          input: '{"a":1}',
          output: '{"b":2}',
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'TaskScheduled', name: 'DoWork', input: '{"y":2}' },
          ],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('COMPLETED')).toBeInTheDocument())
    const panels = document.querySelectorAll('.io .panel')
    expect(panels.length).toBe(2)
    for (const [i, label] of ['Input', 'Output'].entries()) {
      const copies = within(panels[i] as HTMLElement).getAllByRole('button', { name: /copy/i })
      expect(copies).toHaveLength(1)
      expect(copies[0]).toHaveAccessibleName(`Copy ${label}`)
      expect(panels[i].querySelector('.ph .copybtn')).toBeNull()
    }
    const ev = document.querySelector('details.evd .evbody') as HTMLElement
    expect(within(ev).getAllByRole('button', { name: /^Copy Input$/ })).toHaveLength(1)
    expect(ev.querySelector('.lblrow .copybtn')).toBeNull()
  })

  it('shows pendingout while workflow is running with no output', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())

    // .pendingout should be visible
    const pending = document.querySelector('.pendingout')
    expect(pending).not.toBeNull()
    expect(pending!.textContent).toContain('workflow running')
  })

  // -------------------------------------------------------------------------
  // Event timeline: details/summary expand
  // Reconciled for change #2 (static empty events) and #3 (Event ID label):
  // Both events in this fixture have input payloads, so they still render as
  // details.evd with carets. The sequence tag now reads "Event ID N" (change #3).
  // -------------------------------------------------------------------------
  it('renders event history as details.evd with summary and caret', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          input: '{"x":1}',
          history: [
            {
              sequenceId: 0,
              timestamp: '2026-06-26T10:00:00Z',
              type: 'ExecutionStarted',
              name: 'MyWorkflow',
              input: '{"x":1}',
            },
            {
              sequenceId: 1,
              timestamp: '2026-06-26T10:00:01Z',
              type: 'TaskScheduled',
              name: 'DoWork',
              input: '{"y":2}',
            },
          ],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('ExecutionStarted')).toBeInTheDocument())

    // Each event row with payload is a details.evd
    const detailEls = document.querySelectorAll('details.evd')
    expect(detailEls.length).toBe(2)

    // Each has a summary with a caret
    const summaries = document.querySelectorAll('details.evd summary')
    expect(summaries.length).toBe(2)
    expect(summaries[0].querySelector('.caret')).not.toBeNull()
    expect(summaries[0].querySelector('.evtype')!.textContent).toBe('ExecutionStarted')
    expect(summaries[0].querySelector('.evname')!.textContent).toBe('MyWorkflow')

    // evbody payload is rendered with pre.json + highlighted JSON
    const evBody = detailEls[0].querySelector('.evbody')
    expect(evBody).not.toBeNull()
    // Pre inside evbody must have class "json" so CSS color rules apply
    const bodyPre = evBody!.querySelector('pre')
    expect(bodyPre).not.toBeNull()
    expect(bodyPre).toHaveClass('json')
    expect(bodyPre!.querySelector('.k')).not.toBeNull()
  })

  it('timeline assigns correct .node n-* class per event type', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:05Z',
          replayCount: 0,
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'MyWorkflow' },
            { sequenceId: 1, timestamp: '2026-06-26T10:00:01Z', type: 'TaskScheduled', name: 'Step1' },
            { sequenceId: 2, timestamp: '2026-06-26T10:00:02Z', type: 'TaskCompleted', name: 'Step1' },
            { sequenceId: 3, timestamp: '2026-06-26T10:00:03Z', type: 'TaskFailed', name: 'Step2' },
            { sequenceId: 4, timestamp: '2026-06-26T10:00:04Z', type: 'ExecutionCompleted', name: 'MyWorkflow' },
          ],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('ExecutionStarted')).toBeInTheDocument())

    // Reconciled for change #1 (event ordering):
    // ExecutionStarted is pinned FIRST, ExecutionCompleted is pinned LAST.
    // Middle events (TaskScheduled, TaskCompleted, TaskFailed) remain in timestamp order.
    // DOM order: ExecutionStarted, TaskScheduled, TaskCompleted, TaskFailed, ExecutionCompleted
    const nodes = document.querySelectorAll('.node')
    expect(nodes[0].className).toContain('n-start')
    expect(nodes[1].className).toContain('n-sched')
    expect(nodes[2].className).toContain('n-done')
    expect(nodes[3].className).toContain('n-fail')
    expect(nodes[4].className).toContain('n-end')
  })

  // -------------------------------------------------------------------------
  // Purge enabled only in terminal state
  // -------------------------------------------------------------------------
  it('Purge button is disabled while workflow is running', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())

    const purgeBtn = screen.getByText('Purge via Dapr API')
    expect((purgeBtn as HTMLButtonElement).disabled).toBe(true)
  })

  it('Purge button is enabled when workflow is in terminal state', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:10Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('COMPLETED')).toBeInTheDocument())

    const purgeBtn = screen.getByText('Purge via Dapr API')
    expect((purgeBtn as HTMLButtonElement).disabled).toBe(false)
  })

  // -------------------------------------------------------------------------
  // Force delete opens dialog with force=true
  // -------------------------------------------------------------------------
  it('Force delete button opens dialog with force checkbox checked', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())

    // Dialog should not be visible yet
    expect(document.querySelector('[data-cy="confirm-remove"]')).toBeNull()

    // Click Force delete
    await userEvent.click(document.querySelector('[data-cy="wf-remove"]') as HTMLElement)

    // Dialog confirm button should now be in the DOM
    expect(document.querySelector('[data-cy="confirm-remove"]')).not.toBeNull()

    // Force checkbox should be checked (initialForce=true)
    const forceChk = document.querySelector('[data-cy="confirm-force"]') as HTMLInputElement
    expect(forceChk).not.toBeNull()
    expect(forceChk.checked).toBe(true)
  })

  it('Purge button opens dialog with force checkbox unchecked', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'MyWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:10Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('COMPLETED')).toBeInTheDocument())

    await userEvent.click(screen.getByText('Purge via Dapr API'))

    // Dialog should open
    expect(document.querySelector('[data-cy="confirm-remove"]')).not.toBeNull()

    // Force checkbox should NOT be checked (initialForce=false)
    const forceChk = document.querySelector('[data-cy="confirm-force"]') as HTMLInputElement
    expect(forceChk).not.toBeNull()
    expect(forceChk.checked).toBe(false)
  })

  // -------------------------------------------------------------------------
  // Running→Completed transition: refetch replaces history with updated state
  // -------------------------------------------------------------------------
  it('Running→Completed: refetch replaces history with updated server state (all rows present)', async () => {
    // Phase 1: Running with 2 history events
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'OrderWorkflow' },
            { sequenceId: 1, timestamp: '2026-06-26T10:00:01Z', type: 'TaskScheduled', name: 'Charge' },
          ],
        }),
      ),
    )
    const client = makeQueryClient()
    renderDetail(client)
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())
    expect(screen.getByText('ExecutionStarted')).toBeInTheDocument()
    expect(screen.getByText('Charge')).toBeInTheDocument()

    // Phase 2: Same workflow now Completed with 3 events
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:05Z',
          replayCount: 0,
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'OrderWorkflow' },
            { sequenceId: 1, timestamp: '2026-06-26T10:00:01Z', type: 'TaskScheduled', name: 'Charge' },
            { sequenceId: 2, timestamp: '2026-06-26T10:00:05Z', type: 'ExecutionCompleted', name: 'OrderWorkflow' },
          ],
        }),
      ),
    )

    await act(async () => {
      await client.invalidateQueries({ queryKey: ['workflow', 'order', 'abc'] })
    })

    await waitFor(() => expect(screen.getByText('COMPLETED')).toBeInTheDocument())
    expect(screen.getByText('ExecutionStarted')).toBeInTheDocument()
    expect(screen.getByText('Charge')).toBeInTheDocument()
    expect(screen.getByText('ExecutionCompleted')).toBeInTheDocument()
    expect(screen.getAllByText('OrderWorkflow').length).toBeGreaterThan(0)
  })

  // -------------------------------------------------------------------------
  // wf-remove opens confirm-remove dialog (legacy test preserved)
  // -------------------------------------------------------------------------
  it('clicking wf-remove opens confirm-remove dialog', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getAllByText('OrderWorkflow').length).toBeGreaterThan(0))
    expect(document.querySelector('[data-cy="confirm-remove"]')).toBeNull()
    await userEvent.click(document.querySelector('[data-cy="wf-remove"]') as HTMLElement)
    expect(document.querySelector('[data-cy="confirm-remove"]')).not.toBeNull()
  })

  // -------------------------------------------------------------------------
  // Task 5: Full Instance ID in breadcrumb (no ellipsis truncation)
  // -------------------------------------------------------------------------
  const FULL_ID = 'eec84589-11a4-4b01-831c-dce363fae52d'

  function seedFullId() {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: FULL_ID,
          name: 'OrderWorkflow',
          status: 'Completed',
          createdAt: '2026-06-28T10:00:00.000Z',
          lastUpdatedAt: '2026-06-28T10:00:01.000Z',
          replayCount: 0,
          output: '"ok"',
          history: [
            { sequenceId: -1, type: 'OrchestratorStarted', timestamp: '2026-06-28T10:00:00.027Z' },
            { sequenceId: 0, type: 'ExecutionStarted', name: 'OrderWorkflow', input: '{}', timestamp: '2026-06-28T10:00:00.000Z' },
            { sequenceId: 1, type: 'TaskScheduled', name: 'Charge', timestamp: '2026-06-28T10:00:00.100Z' },
            { sequenceId: 2, type: 'ExecutionCompleted', output: '"ok"', timestamp: '2026-06-28T10:00:01.000Z' },
          ],
        }),
      ),
    )
  }

  it('renders the full Instance ID in the breadcrumb (no ellipsis)', async () => {
    seedFullId()
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })
    const cur = container.querySelector('.crumbs .cur') as HTMLElement
    expect(cur.textContent).toBe(FULL_ID)
    expect(cur.textContent).not.toContain('…')
  })

  it('event rows carry unique canonical-index ids (one per history row)', async () => {
    seedFullId() // 4 history rows
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })
    const ids = Array.from(container.querySelectorAll('.timeline .ev')).map((el) => el.id)
    expect(ids).toHaveLength(4)
    // Every row has an id and they are all unique (no collisions).
    expect(ids.every((id) => /^event-\d+$/.test(id))).toBe(true)
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('orders the event timeline ExecutionStarted-first, ExecutionCompleted-last', async () => {
    seedFullId()
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })
    const types = Array.from(container.querySelectorAll('.timeline .evtype')).map((n) => n.textContent)
    expect(types[0]).toBe('ExecutionStarted')
    expect(types[types.length - 1]).toBe('ExecutionCompleted')
  })

  // -------------------------------------------------------------------------
  // Metagrid "Last event" cell: reflects the sorted terminal event and uses
  // the "Event ID N" label (omitting the -1 sentinel), consistent with the
  // timeline — not the raw last array item formatted as "#N".
  // -------------------------------------------------------------------------
  it('Last event cell shows the sorted terminal event with an "Event ID" label (not #N)', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Completed',
          createdAt: '2026-06-28T10:00:00.000Z',
          lastUpdatedAt: '2026-06-28T10:00:01.000Z',
          replayCount: 0,
          output: '"ok"',
          // ExecutionCompleted is the logical terminal event, but the raw
          // history ends with an OrchestratorStarted (seq -1) episode marker.
          history: [
            { sequenceId: 0, type: 'ExecutionStarted', name: 'OrderWorkflow', input: '{}', timestamp: '2026-06-28T10:00:00.000Z' },
            { sequenceId: 2, type: 'ExecutionCompleted', output: '"ok"', timestamp: '2026-06-28T10:00:01.000Z' },
            { sequenceId: -1, type: 'OrchestratorStarted', timestamp: '2026-06-28T10:00:01.005Z' },
          ],
        }),
      ),
    )
    renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })
    // Sorted display pins ExecutionCompleted last; label uses "Event ID 2".
    expect(screen.getByText('ExecutionCompleted · Event ID 2')).toBeInTheDocument()
    // Not the raw last array item (OrchestratorStarted / #-1) nor old #N format.
    expect(screen.queryByText(/#-1/)).toBeNull()
    expect(screen.queryByText(/OrchestratorStarted · /)).toBeNull()
  })

  it('Last event cell links to the newest event row anchor', async () => {
    seedFullId() // newest event is ExecutionCompleted
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })
    const link = container.querySelector('.metagrid a.celllink[href^="#event-"]') as HTMLAnchorElement
    expect(link).not.toBeNull()
    // The link must resolve to a single, unique row that is the ExecutionCompleted event.
    const targetId = link.getAttribute('href')!.slice(1)
    const matches = container.querySelectorAll(`[id="${targetId}"]`)
    expect(matches.length).toBe(1)
    expect(matches[0].querySelector('.evtype')?.textContent).toBe('ExecutionCompleted')
  })

  // Regression: durabletask reuses EventId (sequenceId) across rows — ExecutionStarted/
  // ExecutionCompleted are -1, and the per-episode action counter restarts, so a
  // TaskScheduled and the terminal ExecutionCompleted can BOTH carry sequenceId 0.
  // The Last-event anchor must still target the unique ExecutionCompleted row, not the
  // first colliding element.
  it('Last event link targets a unique row even when sequenceIds collide', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Completed',
          createdAt: '2026-06-28T10:00:00.000Z',
          lastUpdatedAt: '2026-06-28T10:00:01.000Z',
          replayCount: 0,
          output: '"ok"',
          history: [
            { sequenceId: -1, type: 'OrchestratorStarted', timestamp: '2026-06-28T10:00:00.027Z' },
            { sequenceId: -1, type: 'ExecutionStarted', name: 'OrderWorkflow', input: '{}', timestamp: '2026-06-28T10:00:00.000Z' },
            { sequenceId: 0, type: 'TaskScheduled', name: 'Charge', timestamp: '2026-06-28T10:00:00.100Z' },
            { sequenceId: -1, type: 'TaskCompleted', output: '1', timestamp: '2026-06-28T10:00:00.500Z' },
            { sequenceId: 0, type: 'ExecutionCompleted', output: '"ok"', timestamp: '2026-06-28T10:00:01.000Z' },
          ],
        }),
      ),
    )
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })
    const link = container.querySelector('.metagrid a.celllink[href^="#event-"]') as HTMLAnchorElement
    expect(link).not.toBeNull()
    const targetId = link.getAttribute('href')!.slice(1)
    // Anchor id must be unique across all rows...
    expect(container.querySelectorAll(`[id="${targetId}"]`).length).toBe(1)
    // ...and must point at the ExecutionCompleted row, not the colliding TaskScheduled.
    const target = container.querySelector(`[id="${targetId}"]`)!
    expect(target.querySelector('.evtype')?.textContent).toBe('ExecutionCompleted')
  })

  it('links a SubOrchestrationCreated event to the child workflow detail', async () => {
    server.use(
      http.get('/api/workflows/order/parent-1', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'parent-1',
          name: 'ParentWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'ParentWorkflow' },
            { sequenceId: 1, timestamp: '2026-06-26T10:00:01Z', type: 'SubOrchestrationCreated', name: 'ChildWorkflow', instanceId: 'child-9' },
          ],
        }),
      ),
    )
    renderDetail(undefined, '/workflows/order/parent-1')
    await screen.findAllByRole('link', { name: /child-9/ })
    const timeline = document.querySelector('.timeline') as HTMLElement
    const link = within(timeline).getByRole('link', { name: /child-9/ })
    expect(link).toHaveAttribute('href', '/workflows/order/child-9')
  })

  it('child link includes ?store= when parent is rendered with a store param', async () => {
    server.use(
      http.get('/api/workflows/order/parent-1', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'parent-1',
          name: 'ParentWorkflow',
          status: 'Running',
          createdAt: '2026-06-26T10:00:00Z',
          replayCount: 0,
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'ParentWorkflow' },
            { sequenceId: 1, timestamp: '2026-06-26T10:00:01Z', type: 'SubOrchestrationCreated', name: 'ChildWorkflow', instanceId: 'child-9' },
          ],
        }),
      ),
    )
    renderDetail(undefined, '/workflows/order/parent-1?store=redis-auto')
    await screen.findAllByRole('link', { name: /child-9/ })
    const timeline = document.querySelector('.timeline') as HTMLElement
    const link = within(timeline).getByRole('link', { name: /child-9/ })
    expect(link).toHaveAttribute('href', '/workflows/order/child-9?store=redis-auto')
  })
})

describe('WorkflowDetail — store threading', () => {
  beforeEach(() => {
    server.use(http.get('/api/apps', () => HttpResponse.json([{ appId: 'order', health: 'healthy' }])))
  })

  it('forwards ?store=<id> to the workflow fetch', async () => {
    let capturedStore: string | null = null
    server.use(
      http.get('/api/workflows/order/abc', ({ request }) => {
        capturedStore = new URL(request.url).searchParams.get('store')
        return HttpResponse.json({
          appId: 'order', instanceId: 'abc', name: 'OrderWorkflow', status: 'Running',
          createdAt: '2026-06-26T10:00:00Z', replayCount: 0, history: [],
        })
      }),
    )
    renderDetail(undefined, '/workflows/order/abc?store=statestore-b')
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())
    expect(capturedStore).toBe('statestore-b')
  })

  it('the copy-link button copies a URL including the store param', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order', instanceId: 'abc', name: 'OrderWorkflow', status: 'Running',
          createdAt: '2026-06-26T10:00:00Z', replayCount: 0, history: [],
        }),
      ),
    )
    let copied = ''
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: (t: string) => { copied = t; return Promise.resolve() } },
      configurable: true,
    })
    Object.defineProperty(window, 'isSecureContext', { value: true, configurable: true })
    renderDetail(undefined, '/workflows/order/abc?store=statestore-b')
    await waitFor(() => expect(screen.getByText('RUNNING')).toBeInTheDocument())
    await userEvent.click(screen.getByRole('button', { name: /copy link to this workflow/i }))
    expect(copied).toContain('store=statestore-b')
  })
})

// ---------------------------------------------------------------------------
// EventRow unit tests (added to test static/expandable rendering and Event ID label)
// ---------------------------------------------------------------------------

const createdAt = '2026-06-28T10:00:00.000Z'

const stubToast: ToastHandle = { show: () => {} }

function row(event: WorkflowHistoryEvent) {
  return render(
    <EventRow event={event} createdAt={createdAt} isNewest={false} toast={stubToast} anchorId="event-test" appId="order" />,
  )
}

describe('EventRow', () => {
  it('labels a real event with output as "Event ID N" and is expandable', () => {
    const { container } = row({
      type: 'ExecutionCompleted',
      sequenceId: 2,
      timestamp: '2026-06-28T10:00:01.000Z',
      output: '"ok"',
    })
    expect(screen.getByText('Event ID 2')).toBeInTheDocument()
    expect(container.querySelector('details')).not.toBeNull()
  })

  it('renders an empty OrchestratorStarted event as static (no details, no caret, no Event ID)', () => {
    const { container } = row({
      type: 'OrchestratorStarted',
      sequenceId: -1,
      timestamp: '2026-06-28T10:00:00.027Z',
    })
    expect(container.querySelector('details')).toBeNull()
    expect(container.querySelector('.caret')).toBeNull()
    expect(screen.queryByText(/Event ID/)).toBeNull()
    expect(screen.getByText('OrchestratorStarted')).toBeInTheDocument()
    // Caret-width spacer keeps the event name aligned with expandable rows,
    // without introducing a real caret.
    expect(container.querySelector('.caretspace')).not.toBeNull()
    expect(container.querySelector('.caret')).toBeNull()
  })

  it('sets the row id from anchorId and shows a copy-link button', () => {
    const { container } = render(
      <EventRow
        event={{ type: 'ExecutionCompleted', sequenceId: 2, timestamp: '2026-06-28T10:00:01.000Z', output: '"ok"' }}
        createdAt={createdAt}
        isNewest={false}
        toast={stubToast}
        anchorId="event-2"
        appId="order"
      />,
    )
    expect(container.querySelector('#event-2')).not.toBeNull()
    expect(container.querySelector('.evanchor')).not.toBeNull()
  })

  it('shows "Event ID 0" for ExecutionStarted with input (expandable)', () => {
    const { container } = row({
      type: 'ExecutionStarted',
      sequenceId: 0,
      timestamp: createdAt,
      name: 'OrderWorkflow',
      input: '{}',
    })
    expect(screen.getByText('Event ID 0')).toBeInTheDocument()
    expect(container.querySelector('details')).not.toBeNull()
  })

  it('renders the offset and a localized date-time in the timestamp column', () => {
    const ts = '2026-06-28T10:00:05.600Z'
    const { container } = row({
      type: 'ExecutionCompleted',
      sequenceId: 2,
      timestamp: ts,
      output: '"ok"',
    })
    expect(container.querySelector('.t .off')?.textContent).toBe('+5.60s')
    const d = new Date(ts)
    expect(container.querySelector('.t .dt')?.textContent).toBe(
      `${d.toLocaleDateString()} - ${d.toLocaleTimeString()}`,
    )
  })

  it('renders a red error box (type + message + copyable stack trace) for a failed event', async () => {
    const { container } = row({
      type: 'TaskFailed',
      sequenceId: 4,
      timestamp: '2026-06-28T10:00:02.000Z',
      failureDetails: {
        errorType: 'ChargeError',
        message: 'card declined',
        stackTrace: 'at Charge()\n at Run()',
      },
    })
    // Row is expandable (was a bare static row before).
    expect(container.querySelector('details')).not.toBeNull()
    expect(container.querySelector('.evfail')).not.toBeNull()
    expect(screen.getByText('ChargeError')).toBeInTheDocument()
    expect(screen.getByText('card declined')).toBeInTheDocument()
    expect(screen.getByText(/at Charge\(\)/)).toBeInTheDocument()
    expect(screen.getByText('Stack trace')).toBeInTheDocument()
    // Stack trace uses the wrapping class so long frames stay inside the box.
    expect(container.querySelector('.codeblock > pre.wrap')).not.toBeNull()
  })

  it('omits the stack-trace section when a failed event has no stack trace', () => {
    const { container } = row({
      type: 'SubOrchestrationFailed',
      sequenceId: 5,
      timestamp: '2026-06-28T10:00:03.000Z',
      failureDetails: { errorType: 'ChildError', message: 'child boom' },
    })
    expect(container.querySelector('.evfail')).not.toBeNull()
    expect(screen.getByText('child boom')).toBeInTheDocument()
    expect(screen.queryByText('Stack trace')).toBeNull()
  })

  it('shows the timer label in the name cell', () => {
    const { container } = render(
      <EventRow
        event={{
          type: 'TimerCreated', sequenceId: 3, timestamp: '2026-06-28T10:00:01.000Z',
          timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
        }}
        createdAt={createdAt}
        isNewest={false}
        toast={stubToast}
        anchorId="event-1"
        appId="order"
        timerText="wait for event approve · no timeout"
      />,
    )
    const label = screen.getByText('wait for event approve · no timeout')
    expect(label).toHaveClass('muted')
    expect(container.querySelector('.evnamecell')).toContainElement(label)
  })

  it('labels a superseded TimerFired', () => {
    const { container } = render(
      <EventRow
        event={{ type: 'TimerFired', sequenceId: 7, timestamp: '2026-06-28T10:00:09.000Z', scheduledId: 3 }}
        createdAt={createdAt}
        isNewest={false}
        toast={stubToast}
        anchorId="event-5"
        appId="order"
        pair={{ pairId: 3, role: 'end', partnerIndex: null, durationMs: null, endReason: 'superseded' }}
      />,
    )
    expect(screen.getByText('timeout no longer needed')).toBeInTheDocument()
    expect(container.querySelector('[title="No matching scheduled event"]')).toBeNull()
    expect(container.querySelector('.pairchip')).toBeNull()
    // No partner, so the row isn't selectable.
    expect(container.querySelector('.selectable')).toBeNull()
  })

  it('shows ticking elapsed time on an open start row', () => {
    const now = Date.parse('2026-06-28T10:02:00.000Z')
    const openSince = new Date(now - 64_000).toISOString()
    const { container } = render(
      <EventRow
        event={{ type: 'TaskScheduled', sequenceId: 3, timestamp: openSince, name: 'ChargeCard' }}
        createdAt={createdAt}
        isNewest={false}
        toast={stubToast}
        anchorId="event-1"
        appId="order"
        pair={{ pairId: 3, role: 'start', partnerIndex: null, durationMs: null }}
        openSince={openSince}
        now={now}
      />,
    )
    expect(container.querySelector('.pairchip')).toHaveTextContent(/^#3 · 1m 04s$/)
    expect(container.querySelector('.ev')).toHaveClass('open')
  })

  it('shows whole seconds, rounded down, on a ticking open chip', () => {
    const now = Date.parse('2026-06-28T10:02:00.000Z')
    const openSince = new Date(now - 9_900).toISOString()
    const { container } = render(
      <EventRow
        event={{ type: 'TaskScheduled', sequenceId: 3, timestamp: openSince, name: 'ChargeCard' }}
        createdAt={createdAt}
        isNewest={false}
        toast={stubToast}
        anchorId="event-1"
        appId="order"
        pair={{ pairId: 3, role: 'start', partnerIndex: null, durationMs: null }}
        openSince={openSince}
        now={now}
      />,
    )
    expect(container.querySelector('.pairchip')).toHaveTextContent(/^#3 · 9s$/)
  })

  it("hides the name on a wait timer named after its event, keeping the timer label", () => {
    const { container } = render(
      <EventRow
        event={{
          type: 'TimerCreated', sequenceId: 1, timestamp: createdAt, name: 'approve',
          timerOrigin: { kind: 'externalEvent', eventName: 'Approve' },
        }}
        createdAt={createdAt}
        isNewest={false}
        toast={stubToast}
        anchorId="event-1"
        appId="order"
        timerText="wait for event Approve · no timeout"
      />,
    )
    expect(container.querySelector('.evname')).toBeNull()
    expect(container.querySelector('.evtimer')).toHaveTextContent('wait for event Approve · no timeout')
  })

  it('keeps the name on a wait timer whose name differs from its event', () => {
    const { container } = render(
      <EventRow
        event={{
          type: 'TimerCreated', sequenceId: 1, timestamp: createdAt, name: 'approval-timeout',
          timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
        }}
        createdAt={createdAt}
        isNewest={false}
        toast={stubToast}
        anchorId="event-1"
        appId="order"
        timerText="wait for event approve · no timeout"
      />,
    )
    expect(container.querySelector('.evname')).toHaveTextContent('approval-timeout')
  })

  it('shows no elapsed time and no open class without openSince', () => {
    const { container } = render(
      <EventRow
        event={{ type: 'TaskScheduled', sequenceId: 3, timestamp: '2026-06-28T10:00:01.000Z', name: 'Loser' }}
        createdAt={createdAt}
        isNewest={false}
        toast={stubToast}
        anchorId="event-1"
        appId="order"
        pair={{ pairId: 3, role: 'start', partnerIndex: null, durationMs: null }}
      />,
    )
    expect(container.querySelector('.pairchip')).toHaveTextContent(/^#3$/)
    expect(container.querySelector('.ev')).not.toHaveClass('open')
  })
})

describe('WorkflowDetail — pair selection', () => {
  beforeEach(() => {
    server.use(http.get('/api/apps', () => HttpResponse.json([{ appId: 'order', health: 'healthy' }])))
  })

  function seedPair() {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order', instanceId: 'abc', name: 'OrderWorkflow', status: 'Completed',
          createdAt: '2026-06-28T10:00:00.000Z', lastUpdatedAt: '2026-06-28T10:00:01.000Z',
          replayCount: 0, output: '"ok"',
          history: [
            { sequenceId: 0, type: 'ExecutionStarted', name: 'OrderWorkflow', input: '{}', timestamp: '2026-06-28T10:00:00.000Z' },
            { sequenceId: 1, type: 'TaskScheduled', name: 'Charge', input: '{"amt":5}', timestamp: '2026-06-28T10:00:00.100Z' },
            { sequenceId: 2, type: 'TaskCompleted', scheduledId: 1, output: '"charged"', timestamp: '2026-06-28T10:00:00.440Z' },
            { sequenceId: 3, type: 'ExecutionCompleted', output: '"ok"', timestamp: '2026-06-28T10:00:01.000Z' },
          ],
        }),
      ),
    )
  }

  function rowByType(container: HTMLElement, type: string): HTMLElement {
    const row = Array.from(container.querySelectorAll('.timeline .ev')).find(
      (el) => el.querySelector('.evtype')?.textContent === type,
    )
    if (!row) throw new Error(`row ${type} not found`)
    return row as HTMLElement
  }

  it('clicking a paired row selects the pair (both highlighted) and expands the clicked row', async () => {
    seedPair()
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })

    const scheduled = rowByType(container, 'TaskScheduled')
    await userEvent.click(scheduled.querySelector('summary') as HTMLElement)

    expect(rowByType(container, 'TaskScheduled').className).toContain('pair-selected')
    expect(rowByType(container, 'TaskCompleted').className).toContain('pair-selected')
    expect((rowByType(container, 'TaskScheduled').querySelector('details') as HTMLDetailsElement).open).toBe(true)
    // partner highlighted but not expanded
    expect((rowByType(container, 'TaskCompleted').querySelector('details') as HTMLDetailsElement).open).toBe(false)
  })

  it('clicking the selected row again clears the selection and collapses it', async () => {
    seedPair()
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })
    const summary = () => rowByType(container, 'TaskScheduled').querySelector('summary') as HTMLElement

    await userEvent.click(summary())
    expect(rowByType(container, 'TaskScheduled').className).toContain('pair-selected')
    await userEvent.click(summary())
    expect(rowByType(container, 'TaskScheduled').className).not.toContain('pair-selected')
    expect(rowByType(container, 'TaskCompleted').className).not.toContain('pair-selected')
    expect((rowByType(container, 'TaskScheduled').querySelector('details') as HTMLDetailsElement).open).toBe(false)
  })

  it('clicking an unpaired row does not select anything', async () => {
    seedPair()
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })
    await userEvent.click(rowByType(container, 'ExecutionStarted').querySelector('summary') as HTMLElement)
    expect(container.querySelector('.ev.pair-selected')).toBeNull()
  })

  it('clicking the inactive partner moves selection to it (does not clear)', async () => {
    seedPair()
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })

    // Select TaskScheduled (canonical index 1)
    await userEvent.click(rowByType(container, 'TaskScheduled').querySelector('summary') as HTMLElement)
    expect(rowByType(container, 'TaskScheduled').className).toContain('pair-selected')

    // Click TaskCompleted (same pair, different index) — should MOVE selection, not clear
    await userEvent.click(rowByType(container, 'TaskCompleted').querySelector('summary') as HTMLElement)
    expect(rowByType(container, 'TaskCompleted').className).toContain('pair-selected')
    expect(rowByType(container, 'TaskScheduled').className).toContain('pair-selected')
    // Active row moved: TaskCompleted now open, TaskScheduled collapsed
    expect((rowByType(container, 'TaskCompleted').querySelector('details') as HTMLDetailsElement).open).toBe(true)
    expect((rowByType(container, 'TaskScheduled').querySelector('details') as HTMLDetailsElement).open).toBe(false)
  })

  it('navigating via hash to a paired event selects the pair and expands the target', async () => {
    seedPair()
    const { container } = renderDetail()
    await screen.findByRole('heading', { name: 'OrderWorkflow' })

    // TaskCompleted is canonical index 2 -> anchor event-2.
    await act(async () => {
      window.location.hash = '#event-2'
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })

    expect(rowByType(container, 'TaskCompleted').className).toContain('pair-selected')
    expect(rowByType(container, 'TaskScheduled').className).toContain('pair-selected')
    expect((rowByType(container, 'TaskCompleted').querySelector('details') as HTMLDetailsElement).open).toBe(true)

    // reset hash so it doesn't leak into other tests
    await act(async () => { window.location.hash = '' })
  })

  it('does not re-select on refetch after a manual deselect (running workflow)', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order', instanceId: 'abc', name: 'OrderWorkflow', status: 'Running',
          createdAt: '2026-06-28T10:00:00.000Z', replayCount: 0,
          history: [
            { sequenceId: 0, type: 'ExecutionStarted', name: 'OrderWorkflow', input: '{}', timestamp: '2026-06-28T10:00:00.000Z' },
            { sequenceId: 1, type: 'TaskScheduled', name: 'Charge', input: '{"amt":5}', timestamp: '2026-06-28T10:00:00.100Z' },
            { sequenceId: 2, type: 'TaskCompleted', scheduledId: 1, output: '"charged"', timestamp: '2026-06-28T10:00:00.440Z' },
          ],
        }),
      ),
    )
    const client = makeQueryClient()
    const { container } = renderDetail(client)
    await screen.findByRole('heading', { name: 'OrderWorkflow' })

    // Navigate via hash to TaskCompleted (canonical index 2) -> selects the pair.
    await act(async () => {
      window.location.hash = '#event-2'
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })
    expect(rowByType(container, 'TaskCompleted').className).toContain('pair-selected')

    // Manually deselect by clicking the active row.
    await userEvent.click(rowByType(container, 'TaskCompleted').querySelector('summary') as HTMLElement)
    expect(container.querySelector('.ev.pair-selected')).toBeNull()

    // A poll arrives with grown history; the hash still points at #event-2.
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order', instanceId: 'abc', name: 'OrderWorkflow', status: 'Running',
          createdAt: '2026-06-28T10:00:00.000Z', replayCount: 0,
          history: [
            { sequenceId: 0, type: 'ExecutionStarted', name: 'OrderWorkflow', input: '{}', timestamp: '2026-06-28T10:00:00.000Z' },
            { sequenceId: 1, type: 'TaskScheduled', name: 'Charge', input: '{"amt":5}', timestamp: '2026-06-28T10:00:00.100Z' },
            { sequenceId: 2, type: 'TaskCompleted', scheduledId: 1, output: '"charged"', timestamp: '2026-06-28T10:00:00.440Z' },
            { sequenceId: 3, type: 'TimerCreated', timestamp: '2026-06-28T10:00:00.900Z' },
          ],
        }),
      ),
    )
    await act(async () => { await client.invalidateQueries({ queryKey: ['workflow', 'order', 'abc'] }) })
    // Wait for the refetch to complete and the new event to appear in the DOM.
    await waitFor(() => {
      const rows = Array.from(container.querySelectorAll('.timeline .ev'))
      const timerRow = rows.find(el => el.querySelector('.evtype')?.textContent === 'TimerCreated')
      expect(timerRow).toBeTruthy()
    })

    // Selection must remain cleared — the poll must not re-assert the dismissed selection.
    expect(container.querySelector('.ev.pair-selected')).toBeNull()

    await act(async () => { window.location.hash = '' })
  })

  it('does not re-scroll to the hash target on poll refetches, only on real hash changes', async () => {
    const scrollSpy = vi.fn()
    const orig = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = scrollSpy
    try {
      server.use(
        http.get('/api/workflows/order/abc', () =>
          HttpResponse.json({
            appId: 'order', instanceId: 'abc', name: 'OrderWorkflow', status: 'Running',
            createdAt: '2026-06-28T10:00:00.000Z', replayCount: 0,
            history: [
              { sequenceId: 0, type: 'ExecutionStarted', name: 'OrderWorkflow', input: '{}', timestamp: '2026-06-28T10:00:00.000Z' },
              { sequenceId: 1, type: 'TaskScheduled', name: 'Charge', input: '{"amt":5}', timestamp: '2026-06-28T10:00:00.100Z' },
              { sequenceId: 2, type: 'TaskCompleted', scheduledId: 1, output: '"charged"', timestamp: '2026-06-28T10:00:00.440Z' },
            ],
          }),
        ),
      )
      const client = makeQueryClient()
      const { container } = renderDetail(client)
      await screen.findByRole('heading', { name: 'OrderWorkflow' })

      // Real navigation to #event-2 scrolls once.
      await act(async () => {
        window.location.hash = '#event-2'
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      const callsAfterNav = scrollSpy.mock.calls.length
      expect(callsAfterNav).toBeGreaterThan(0)

      // A poll arrives with grown history — pairIndex changes, hash does not.
      server.use(
        http.get('/api/workflows/order/abc', () =>
          HttpResponse.json({
            appId: 'order', instanceId: 'abc', name: 'OrderWorkflow', status: 'Running',
            createdAt: '2026-06-28T10:00:00.000Z', replayCount: 0,
            history: [
              { sequenceId: 0, type: 'ExecutionStarted', name: 'OrderWorkflow', input: '{}', timestamp: '2026-06-28T10:00:00.000Z' },
              { sequenceId: 1, type: 'TaskScheduled', name: 'Charge', input: '{"amt":5}', timestamp: '2026-06-28T10:00:00.100Z' },
              { sequenceId: 2, type: 'TaskCompleted', scheduledId: 1, output: '"charged"', timestamp: '2026-06-28T10:00:00.440Z' },
              { sequenceId: 3, type: 'TimerCreated', timestamp: '2026-06-28T10:00:00.900Z' },
            ],
          }),
        ),
      )
      await act(async () => { await client.invalidateQueries({ queryKey: ['workflow', 'order', 'abc'] }) })
      await waitFor(() => {
        const rows = Array.from(container.querySelectorAll('.timeline .ev'))
        expect(rows.some((el) => el.querySelector('.evtype')?.textContent === 'TimerCreated')).toBe(true)
      })

      // The viewport must NOT have been yanked by the refetch.
      expect(scrollSpy.mock.calls.length).toBe(callsAfterNav)

      // A genuine hash change still scrolls.
      await act(async () => {
        window.location.hash = '#event-1'
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      expect(scrollSpy.mock.calls.length).toBeGreaterThan(callsAfterNav)
    } finally {
      if (orig) Element.prototype.scrollIntoView = orig
      else delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
      await act(async () => { window.location.hash = '' })
    }
  })
})

describe('WorkflowDetail — failure banner', () => {
  beforeEach(() => {
    server.use(http.get('/api/apps', () => HttpResponse.json([{ appId: 'order', health: 'healthy' }])))
  })

  it('shows a failure banner with type + message, stack trace hidden until toggled', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Failed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:05Z',
          replayCount: 0,
          failureDetails: {
            errorType: 'System.InvalidOperationException',
            message: 'boom',
            stackTrace: 'at Foo()\n at Bar()',
          },
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'OrderWorkflow' },
            { sequenceId: 1, timestamp: '2026-06-26T10:00:05Z', type: 'ExecutionFailed', failureDetails: { errorType: 'System.InvalidOperationException', message: 'boom', stackTrace: 'at Foo()\n at Bar()' } },
          ],
        }),
      ),
    )
    renderDetail()
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('System.InvalidOperationException')
    expect(banner).toHaveTextContent('boom')
    // Stack trace hidden initially. Scope to the banner: the same stack-trace
    // text also appears in the per-event .evfail box (Task 2), which is present
    // in the DOM even while its <details> is collapsed — so a page-wide query
    // would match that instead. within(banner) asserts the banner's own toggle.
    expect(within(banner).queryByText(/at Foo\(\)/)).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: /show stack trace/i }))
    expect(within(banner).getByText(/at Foo\(\)/)).toBeInTheDocument()
    // Stack trace uses the wrapping class so long frames stay inside the banner.
    expect(banner.querySelector('.codeblock > pre.wrap')).not.toBeNull()
  })

  it('stack-trace copy toast shows in the shared toast, outside the alert', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order', instanceId: 'abc', name: 'OrderWorkflow', status: 'Failed',
          createdAt: '2026-06-26T10:00:00Z', lastUpdatedAt: '2026-06-26T10:00:05Z', replayCount: 0,
          failureDetails: { errorType: 'System.InvalidOperationException', message: 'boom', stackTrace: 'at Foo()' },
          history: [],
        }),
      ),
    )
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: () => Promise.resolve() },
      configurable: true,
    })
    Object.defineProperty(window, 'isSecureContext', { value: true, configurable: true })
    renderDetail(undefined, undefined, true)
    const banner = await screen.findByRole('alert')
    await userEvent.click(screen.getByRole('button', { name: /show stack trace/i }))
    await userEvent.click(within(banner).getByRole('button', { name: 'Copy Stack trace' }))
    const msg = await screen.findByText('Stack trace copied')
    expect(banner.contains(msg)).toBe(false)
    expect(document.querySelectorAll('.toast')).toHaveLength(1)
  })

  it('shows no failure banner for a completed workflow', async () => {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status: 'Completed',
          createdAt: '2026-06-26T10:00:00Z',
          lastUpdatedAt: '2026-06-26T10:00:05Z',
          replayCount: 0,
          history: [
            { sequenceId: 0, timestamp: '2026-06-26T10:00:00Z', type: 'ExecutionStarted', name: 'OrderWorkflow' },
          ],
        }),
      ),
    )
    renderDetail()
    await waitFor(() => expect(screen.getByText('COMPLETED')).toBeInTheDocument())
    expect(screen.queryByRole('alert')).toBeNull()
  })
})

describe('WorkflowDetail — Waiting on', () => {
  const NOW = Date.UTC(2026, 5, 26, 10, 30, 0)
  const at = (offsetMs: number) => new Date(NOW + offsetMs).toISOString()
  const started = { sequenceId: -1, timestamp: at(-60_000), type: 'ExecutionStarted', name: 'OrderWorkflow' }

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
    server.use(http.get('/api/apps', () => HttpResponse.json([{ appId: 'order', health: 'healthy' }])))
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  function serve(history: object[], status = 'Running') {
    server.use(
      http.get('/api/workflows/order/abc', () =>
        HttpResponse.json({
          appId: 'order',
          instanceId: 'abc',
          name: 'OrderWorkflow',
          status,
          createdAt: at(-60_000),
          lastUpdatedAt: at(-1_000),
          replayCount: 0,
          history: [started, ...history],
        }),
      ),
    )
  }

  async function waitingField() {
    const label = await screen.findByText('Waiting on')
    return label.closest('.waiting') as HTMLElement
  }

  const chips = (field: HTMLElement) => Array.from(field.querySelectorAll<HTMLElement>('.waitchip'))

  it('shows Waiting on with an external-event chip for a running instance', async () => {
    serve([
      {
        sequenceId: 0, timestamp: at(-1_000), type: 'TimerCreated',
        timerOrigin: { kind: 'externalEvent', eventName: 'approve' }, fireAt: at(600_000),
      },
    ])
    renderDetail()
    const field = await waitingField()
    const [chip] = chips(field)
    expect(chip).toHaveTextContent('external event')
    expect(chip).toHaveTextContent('approve')
    expect(chip).toHaveTextContent('timeout in 10m 00s')
    expect(chip).toHaveAttribute('href', '#event-1')
  })

  it('shows no timeout for an indefinite wait', async () => {
    serve([
      {
        sequenceId: 0, timestamp: at(-1_000), type: 'TimerCreated',
        timerOrigin: { kind: 'externalEvent', eventName: 'approve' },
      },
    ])
    renderDetail()
    const [chip] = chips(await waitingField())
    expect(chip).toHaveTextContent('external event approve · no timeout')
  })

  it('shows an activity chip with elapsed time', async () => {
    serve([{ sequenceId: 0, timestamp: at(-12_000), type: 'TaskScheduled', name: 'ChargeCard' }])
    renderDetail()
    const [chip] = chips(await waitingField())
    expect(chip).toHaveTextContent('activity')
    expect(chip).toHaveTextContent('ChargeCard')
    expect(chip).toHaveTextContent('running 12s')
  })

  it('links a child workflow chip to the child instance', async () => {
    serve([
      { sequenceId: 0, timestamp: at(-5_000), type: 'SubOrchestrationCreated', name: 'ChildWorkflow', instanceId: 'child-1' },
    ])
    renderDetail()
    const [chip] = chips(await waitingField())
    expect(chip).toHaveTextContent('child workflow ChildWorkflow · child-1')
    const link = within(chip).getByRole('link', { name: 'child-1' })
    expect(link.getAttribute('href')).toContain('/workflows/order/child-1')
    expect(within(chip).getByRole('link', { name: /child workflow/ })).toHaveAttribute('href', '#event-1')
  })

  it('shows resume first and dims the rest when suspended', async () => {
    serve(
      [
        { sequenceId: 0, timestamp: at(-12_000), type: 'TaskScheduled', name: 'ChargeCard' },
        { sequenceId: 1, timestamp: at(-11_000), type: 'TaskScheduled', name: 'Ship' },
      ],
      'Suspended',
    )
    renderDetail()
    const all = chips(await waitingField())
    expect(all).toHaveLength(3)
    expect(all[0]).toHaveTextContent(/^resume$/)
    expect(all[0]).not.toHaveClass('dim')
    expect(all[1]).toHaveClass('dim')
    expect(all[2]).toHaveClass('dim')
  })

  it("shows the full fire time in the timer chip's tooltip", async () => {
    serve([{ sequenceId: 0, timestamp: at(-1_000), type: 'TimerCreated', name: 'nightly', fireAt: at(57 * 60_000) }])
    renderDetail()
    const [chip] = chips(await waitingField())
    expect(chip).toHaveTextContent('fires in 57m 00s')
    expect(chip).toHaveAttribute('title', formatDateTime(at(57 * 60_000)))
  })

  it('names the retried activity in a retry chip', async () => {
    serve([
      { sequenceId: 0, timestamp: at(-3_000), type: 'TaskScheduled', name: 'ChargeCard', taskExecutionId: 'te-1' },
      { sequenceId: 1, timestamp: at(-2_000), type: 'TaskFailed', scheduledId: 0 },
      {
        sequenceId: 2, timestamp: at(-1_000), type: 'TimerCreated',
        timerOrigin: { kind: 'activityRetry', taskExecutionId: 'te-1' }, fireAt: at(5_000),
      },
      {
        sequenceId: 3, timestamp: at(-1_000), type: 'TimerCreated',
        timerOrigin: { kind: 'activityRetry', taskExecutionId: 'te-9' }, fireAt: at(5_000),
      },
    ])
    renderDetail()
    const all = chips(await waitingField())
    expect(all).toHaveLength(2)
    expect(all[0]).toHaveTextContent('retry ChargeCard · in 5s')
    expect(all[1]).toHaveTextContent(/^retry · in 5s$/)
  })

  it('ticks a countdown across a re-render', async () => {
    serve([{ sequenceId: 0, timestamp: at(-1_000), type: 'TimerCreated', fireAt: at(10_000) }])
    renderDetail()
    const field = await waitingField()
    expect(chips(field)[0]).toHaveTextContent('fires in 10s')
    vi.setSystemTime(NOW + 2_000)
    // The page's 1-second wall clock re-renders it and reads the new time.
    await waitFor(() => expect(chips(field)[0]).toHaveTextContent('fires in 8s'), { timeout: 2_500 })
  })

  it('links resume to the latest ExecutionSuspended row', async () => {
    serve(
      [
        { sequenceId: 0, timestamp: at(-12_000), type: 'TaskScheduled', name: 'ChargeCard' },
        { sequenceId: -1, timestamp: at(-10_000), type: 'ExecutionSuspended' },
        { sequenceId: -1, timestamp: at(-8_000), type: 'ExecutionResumed' },
        { sequenceId: -1, timestamp: at(-6_000), type: 'ExecutionSuspended' },
      ],
      'Suspended',
    )
    renderDetail()
    const resume = chips(await waitingField())[0]
    expect(resume).toHaveTextContent(/^resume$/)
    expect(resume.tagName).toBe('A')
    expect(resume).toHaveAttribute('href', '#event-4')
  })

  it('shows resume as plain text when the history has no ExecutionSuspended', async () => {
    serve([{ sequenceId: 0, timestamp: at(-12_000), type: 'TaskScheduled', name: 'ChargeCard' }], 'Suspended')
    renderDetail()
    const resume = chips(await waitingField())[0]
    expect(resume).toHaveTextContent(/^resume$/)
    expect(resume.tagName).toBe('SPAN')
    expect(resume).not.toHaveAttribute('href')
  })

  it.each(['Pending', 'Completed', 'Failed', 'Terminated'])('hides Waiting on for %s', async (status) => {
    // An open TaskScheduled (e.g. a WhenAny loser on a Completed instance) must not show.
    serve([{ sequenceId: 0, timestamp: at(-12_000), type: 'TaskScheduled', name: 'Loser' }], status)
    renderDetail()
    await waitFor(() => expect(screen.getByText(status.toUpperCase())).toBeInTheDocument())
    expect(screen.queryByText('Waiting on')).toBeNull()
    expect(document.querySelector('.waiting')).toBeNull()
  })

  it('shows the empty message when running with nothing open', async () => {
    serve([])
    renderDetail()
    const field = await waitingField()
    expect(field).toHaveTextContent(
      "Nothing open in the history. Some SDKs don't record an external-event wait that has no timeout: SDKs older than Dapr 1.18, the JS SDK, and .NET's WaitForExternalEventAsync without a timeout.",
    )
    expect(chips(field)).toHaveLength(0)
  })

  it('shows four chips and +2 more for six open items', async () => {
    serve(
      [0, 1, 2, 3, 4, 5].map((i) => ({
        sequenceId: i, timestamp: at(-10_000 + i), type: 'TaskScheduled', name: `Act${i}`,
      })),
    )
    renderDetail()
    const field = await waitingField()
    expect(chips(field)).toHaveLength(4)
    const more = within(field).getByRole('link', { name: '+2 more' })
    expect(more).toHaveAttribute('href', '#event-5')
  })

  it('rounds countdowns up to whole seconds', async () => {
    serve([
      {
        sequenceId: 0, timestamp: at(-1_000), type: 'TimerCreated', name: 'nap',
        timerOrigin: { kind: 'createTimer' }, fireAt: at(9_400),
      },
    ])
    renderDetail()
    const [chip] = chips(await waitingField())
    expect(chip).toHaveTextContent(/^timer nap · fires in 10s$/)
  })

  it('rounds a just-due countdown up to 1s, not 0s', async () => {
    serve([
      {
        sequenceId: 0, timestamp: at(-1_000), type: 'TimerCreated', name: 'nap',
        timerOrigin: { kind: 'createTimer' }, fireAt: at(300),
      },
    ])
    renderDetail()
    const [chip] = chips(await waitingField())
    expect(chip).toHaveTextContent(/^timer nap · fires in 1s$/)
  })

  it('rounds activity elapsed time down to whole seconds', async () => {
    serve([{ sequenceId: 0, timestamp: at(-9_900), type: 'TaskScheduled', name: 'ChargeCard' }])
    renderDetail()
    const [chip] = chips(await waitingField())
    expect(chip).toHaveTextContent(/^activity ChargeCard · running 9s$/)
  })

  it('dims +N more when suspended', async () => {
    serve(
      [0, 1, 2, 3, 4, 5].map((i) => ({
        sequenceId: i, timestamp: at(-10_000 + i), type: 'TaskScheduled', name: `Act${i}`,
      })),
      'Suspended',
    )
    renderDetail()
    const field = await waitingField()
    expect(within(field).getByRole('link', { name: '+2 more' })).toHaveClass('dim')
  })

  it('does not dim +N more while running', async () => {
    serve(
      [0, 1, 2, 3, 4, 5].map((i) => ({
        sequenceId: i, timestamp: at(-10_000 + i), type: 'TaskScheduled', name: `Act${i}`,
      })),
    )
    renderDetail()
    const field = await waitingField()
    expect(within(field).getByRole('link', { name: '+2 more' })).not.toHaveClass('dim')
  })

  it("links an external-event wait's chip to its EventRaised row and shows the waited duration", async () => {
    serve([
      {
        sequenceId: 0, timestamp: at(-30_000), type: 'TimerCreated',
        timerOrigin: { kind: 'externalEvent', eventName: 'approve' }, fireAt: at(570_000),
      },
      { sequenceId: -1, timestamp: at(-10_000), type: 'EventRaised', name: 'approve' },
    ])
    renderDetail()
    const waitRow = await waitFor(() => {
      const el = document.getElementById('event-1')
      if (!el) throw new Error('no row')
      return el
    })
    expect(waitRow).toHaveTextContent('wait for event approve · timeout 10m 00s')
    const startChip = within(waitRow).getByRole('link', { name: 'Jump to result' })
    expect(startChip).toHaveAttribute('href', '#event-2')
    const raisedRow = document.getElementById('event-2')!
    const endChip = within(raisedRow).getByRole('link', { name: 'Jump to scheduled' })
    expect(endChip).toHaveAttribute('href', '#event-1')
    expect(endChip).toHaveTextContent('#0 ↑ 20s')
  })

  it('marks open start rows with a ticking elapsed chip while running', async () => {
    serve([{ sequenceId: 0, timestamp: at(-64_000), type: 'TaskScheduled', name: 'ChargeCard' }])
    renderDetail()
    await waitingField()
    const openRow = document.getElementById('event-1')!
    expect(openRow).toHaveClass('open')
    expect(openRow.querySelector('.pairchip')).toHaveTextContent(/^#0 · 1m 04s$/)
  })

  it('does not mark open start rows once the workflow is terminal', async () => {
    serve([{ sequenceId: 0, timestamp: at(-64_000), type: 'TaskScheduled', name: 'Loser' }], 'Completed')
    renderDetail()
    await waitFor(() => expect(document.getElementById('event-1')).not.toBeNull())
    const loser = document.getElementById('event-1')!
    expect(loser).not.toHaveClass('open')
    expect(loser.querySelector('.pairchip')).toHaveTextContent(/^#0$/)
  })

  it('keeps a superseded TimerFired out of its wait\'s pair hover', async () => {
    serve([
      {
        sequenceId: 0, timestamp: at(-30_000), type: 'TimerCreated',
        timerOrigin: { kind: 'externalEvent', eventName: 'approve' }, fireAt: at(-5_000),
      },
      { sequenceId: -1, timestamp: at(-10_000), type: 'EventRaised', name: 'approve' },
      { sequenceId: 1, timestamp: at(-5_000), type: 'TimerFired', scheduledId: 0, fireAt: at(-5_000) },
    ])
    renderDetail()
    await waitFor(() => expect(document.getElementById('event-3')).not.toBeNull())
    const superseded = document.getElementById('event-3')!
    expect(superseded).toHaveTextContent('timeout no longer needed')
    const startChip = within(document.getElementById('event-1')!).getByRole('link', { name: 'Jump to result' })
    act(() => {
      startChip.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    await waitFor(() => expect(document.getElementById('event-1')).toHaveClass('pair-hover'))
    expect(document.getElementById('event-2')).toHaveClass('pair-hover')
    expect(superseded).not.toHaveClass('pair-hover')
  })

  it('shows due when a countdown has passed', async () => {
    serve([
      {
        sequenceId: 0, timestamp: at(-60_000), type: 'TimerCreated', name: 'nap',
        timerOrigin: { kind: 'createTimer' }, fireAt: at(-5_000),
      },
    ])
    renderDetail()
    const [chip] = chips(await waitingField())
    expect(chip).toHaveTextContent('timer nap · due')
    expect(chip.textContent).not.toMatch(/fires in/)
  })
})
