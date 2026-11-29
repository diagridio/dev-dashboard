import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createMemoryRouter, RouterProvider } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { describe, it, expect, vi } from 'vitest'
import { server } from '../test/setup'
import { makeQueryClient, QueryProvider } from '../lib/query'
import { RefreshProvider } from '../lib/refresh'
import { trackAction } from '../lib/telemetry'
import { Applications } from './Applications'

vi.mock('../lib/telemetry', () => ({
  trackAction: vi.fn(),
  trackView: vi.fn(),
  trackError: vi.fn(),
  setTelemetryContext: vi.fn(),
  removeTelemetryContext: vi.fn(),
  initTelemetry: vi.fn(),
}))

function renderAt() {
  const client = makeQueryClient()
  const router = createMemoryRouter(
    [
      { path: '/', element: <Applications /> },
      { path: '/apps/:appId', element: <div>detail</div> },
    ],
    { initialEntries: ['/'], future: { v7_relativeSplatPath: true } },
  )
  return render(
    <QueryProvider client={client}>
      <RefreshProvider>
        <RouterProvider router={router} future={{ v7_startTransition: true }} />
      </RefreshProvider>
    </QueryProvider>,
  )
}

const baseApp = {
  appId: 'order',
  health: 'healthy' as const,
  runtime: 'go',
  httpPort: 3500,
  grpcPort: 50001,
  appPort: 8080,
  daprdPid: 48230,
  appPid: 48213,
  cliPid: 0,
  age: '14m',
  created: '',
  runTemplate: '',
}

function mockApps(apps: object[]) {
  server.use(http.get('/api/apps', () => HttpResponse.json(apps)))
}

const sampleApps = [
  {
    ...baseApp,
  },
  {
    appId: 'shipping',
    health: 'starting',
    runtime: 'python',
    httpPort: 3501,
    grpcPort: 50002,
    appPort: 8090,
    daprdPid: 48231,
    appPid: 0,
    cliPid: 0,
    age: '3s',
    created: '',
    runTemplate: 'dapr.yaml',
  },
]

const stoppedApp = {
  ...baseApp,
  appId: 'orders',
  appStatus: 'stopped',
  daprdStatus: 'stopped',
  daprdPid: 0,
  appPid: 0,
}

describe('Applications', () => {
  it('renders an app row with a link to detail', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json(sampleApps)))
    renderAt()
    const link = await screen.findByRole('link', { name: 'order' })
    expect(link).toHaveAttribute('href', '/apps/order')
  })

  it('renders a stats row with running/healthy/starting/unhealthy counts', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json(sampleApps)))
    renderAt()
    // Wait for data
    await screen.findByRole('link', { name: 'order' })
    // Stat labels (uppercased via CSS; assert on the source text)
    expect(screen.getByText(/apps running/i)).toBeInTheDocument()
    expect(screen.getAllByText(/^healthy$/i).length).toBeGreaterThanOrEqual(1)
    expect(screen.getAllByText(/^starting$/i).length).toBeGreaterThanOrEqual(1)
    expect(screen.getByText('Unhealthy')).toBeInTheDocument()
    // The run-template stat card is gone; only the Mode table column header remains.
    expect(screen.getAllByText(/^mode$/i)).toHaveLength(1)
  })

  it('unhealthy stat shows 0 without the bad class when all apps are fine', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json(sampleApps)))
    renderAt()
    await screen.findByRole('link', { name: 'order' })
    const num = screen.getByText('Unhealthy').previousElementSibling as HTMLElement
    expect(num).toHaveTextContent('0')
    expect(num).not.toHaveClass('bad')
  })

  it('unhealthy stat counts unhealthy apps (not unknown) and turns bad', async () => {
    mockApps([
      { ...baseApp },
      { ...baseApp, appId: 'billing', health: 'unhealthy' },
      { ...baseApp, appId: 'primes-go', source: 'compose', sidecarReachable: false, health: 'unknown' },
    ])
    renderAt()
    await screen.findByRole('link', { name: 'billing' })
    const num = screen.getByText('Unhealthy').previousElementSibling as HTMLElement
    expect(num).toHaveTextContent('1')
    expect(num).toHaveClass('bad')
  })

  it('shows the Konami code in mono, centred, at the bottom of the empty state', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json([])))
    const { container } = renderAt()
    const hint = await screen.findByText('↑ ↑ ↓ ↓ ← → ← → B A')
    expect(hint).toHaveClass('konami-hint')
    expect(hint).toHaveAccessibleName('Konami code')
    const page = container.querySelector('.page')
    expect(page?.lastElementChild).toBe(hint)
    // The empty state fills the frame, so the hint sits near its bottom (see .page-fill in theme.css).
    expect(page).toHaveClass('page-fill')
  })

  it('does not show the Konami code when there are apps', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json(sampleApps)))
    const { container } = renderAt()
    await screen.findByRole('link', { name: 'order' })
    expect(screen.queryByLabelText('Konami code')).toBeNull()
    expect(container.querySelector('.page-fill')).toBeNull()
  })

  it('shows an empty state when no apps', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json([])))
    renderAt()
    await waitFor(() => expect(screen.getByText(/no dapr apps/i)).toBeInTheDocument())
  })

  it('shows the configurable getting-started hint with its links when no apps', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json([])))
    renderAt()
    const hint = await screen.findByTestId('empty-hint')
    // Copy comes from src/content/empty-states.yaml, links rendered from its markdown.
    expect(hint).toHaveTextContent(/new to dapr\?/i)
    const link = within(hint).getByRole('link', { name: /quickstarts/i })
    expect(link).toHaveAttribute('href', 'https://github.com/dapr/quickstarts')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveClass('celllink')
  })

  it('encourages learning Dapr via Dapr University course links when no apps', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json([])))
    renderAt()
    const learn = await screen.findByTestId('empty-learn')
    // Copy comes from src/content/empty-states.yaml (key: learn).
    expect(learn).toHaveTextContent(/dapr university/i)
    const courses: [RegExp, string][] = [
      [/dapr 101/i, 'https://www.diagrid.io/university/dapr-101'],
      [/workflow/i, 'https://www.diagrid.io/university/dapr-workflow'],
      [/pub\/sub/i, 'https://www.diagrid.io/university/dapr-pubsub'],
    ]
    for (const [name, url] of courses) {
      const link = within(learn).getByRole('link', { name })
      expect(link.getAttribute('href')?.startsWith(`${url}?`)).toBe(true)
      expect(link).toHaveAttribute('target', '_blank')
      expect(link).toHaveClass('celllink')
    }
  })

  it('App ID link uses the table text color (celllink class)', async () => {
    server.use(http.get('/api/apps', () => HttpResponse.json(sampleApps)))
    renderAt()
    // The App ID link must use the table text color (class celllink), not a default/visited link color.
    expect(await screen.findByRole('link', { name: 'order' })).toHaveClass('celllink')
  })

  it('labels compose-discovered apps and shows the publish-port hint when unreachable', async () => {
    mockApps([
      {
        ...baseApp,
        appId: 'primes-go',
        source: 'compose',
        composeProject: 'saga',
        sidecarReachable: false,
        health: 'unknown',
        runTemplate: '',
      },
    ])
    renderAt()
    const composeCells = await screen.findAllByText('Compose')
    expect(composeCells.length).toBeGreaterThanOrEqual(1)
    const hint = screen.getByTitle(/publish the daprd HTTP port/i)
    expect(hint).toBeInTheDocument()
  })

  it("uses the scan's sidecar hint for an unreachable compose app when there is one", async () => {
    const sidecarHint = `daprd's HTTP port 3500 isn't published to the host; publish port 3500 on the "app" service`
    mockApps([
      {
        ...baseApp,
        appId: 'primes-go',
        source: 'compose',
        composeProject: 'saga',
        sidecarReachable: false,
        sidecarHint,
        health: 'unknown',
        runTemplate: '',
      },
    ])
    renderAt()
    expect(await screen.findByTitle(sidecarHint)).toBeInTheDocument()
    expect(screen.queryByTitle(/e\.g\. 3500:3500/i)).not.toBeInTheDocument()
  })

  it('labels testcontainers apps', async () => {
    mockApps([
      { ...baseApp, appId: 'workflow-patterns-app', source: 'testcontainers', runTemplate: '' },
    ])
    renderAt()
    const cells = await screen.findAllByText('TestContainers')
    expect(cells.length).toBeGreaterThanOrEqual(1)
  })

  it('does not show the hint for reachable compose apps', async () => {
    mockApps([
      { ...baseApp, appId: 'primes-go', source: 'compose', composeProject: 'saga', sidecarReachable: true, runTemplate: '' },
    ])
    renderAt()
    const composeCells = await screen.findAllByText('Compose')
    expect(composeCells.length).toBeGreaterThanOrEqual(1)
    expect(screen.queryByTitle(/publish the daprd HTTP port/i)).not.toBeInTheDocument()
  })

  it('sets the document title to Applications', async () => {
    mockApps(sampleApps)
    renderAt()
    await waitFor(() => expect(document.title).toBe('Applications | Diagrid Dev Dashboard'))
  })

  it('compose apps show the app id in bold with the container name underneath, still linking by container name', async () => {
    mockApps([
      { ...baseApp, appId: 'daprmq-service', instanceKey: 'daprmq-host-1', source: 'compose', composeProject: 'dapr-mq', sidecarReachable: true, runTemplate: '' },
      { ...baseApp, appId: 'daprmq-service', instanceKey: 'daprmq-host-2', source: 'compose', composeProject: 'dapr-mq', sidecarReachable: true, runTemplate: '' },
    ])
    renderAt()
    const link1 = await screen.findByRole('link', { name: /daprmq-host-1/ })
    expect(link1).toHaveAttribute('href', '/apps/daprmq-host-1')
    expect(screen.getByRole('link', { name: /daprmq-host-2/ })).toHaveAttribute('href', '/apps/daprmq-host-2')
    // The app id is the primary line; the container name renders as the muted secondary line.
    expect(link1.textContent!.startsWith('daprmq-service')).toBe(true)
    expect(link1.querySelector('.muted')).toHaveTextContent('daprmq-host-1')
  })

  it('non-compose apps render a single-line app id and link by app id', async () => {
    mockApps([{ ...baseApp, instanceKey: 'order' }])
    renderAt()
    const link = await screen.findByRole('link', { name: 'order' })
    expect(link).toHaveAttribute('href', '/apps/order')
  })

  it('shows the aspire label as muted secondary text when it differs from the app id', async () => {
    mockApps([{ ...baseApp, appId: 'order', isAspire: true, label: 'Order Service' }])
    renderAt()
    const link = await screen.findByRole('link', { name: /order/ })
    expect(link.textContent!.startsWith('order')).toBe(true)
    expect(link.querySelector('.muted')).toHaveTextContent('Order Service')
  })

  it('does not duplicate the app id when the aspire label equals it or is absent', async () => {
    mockApps([
      { ...baseApp, appId: 'order', isAspire: true, label: 'order' },
      { ...baseApp, appId: 'shipping', isAspire: true },
    ])
    renderAt()
    const orderLink = await screen.findByRole('link', { name: 'order' })
    expect(orderLink.querySelector('.muted')).toBeNull()
    const shippingLink = screen.getByRole('link', { name: 'shipping' })
    expect(shippingLink.querySelector('.muted')).toBeNull()
  })

  it('renders stopped instances distinctly and excludes them from the running count', async () => {
    mockApps([
      { ...baseApp, appId: 'live', appStatus: 'running', daprdStatus: 'running' },
      {
        ...baseApp,
        appId: 'halted',
        health: 'unknown',
        httpPort: 0,
        grpcPort: 0,
        appPort: 0,
        daprdPid: 0,
        appPid: 0,
        age: '',
        appStatus: 'stopped',
        daprdStatus: 'stopped',
      },
    ])
    renderAt()
    await waitFor(() => expect(screen.getByText('halted')).toBeInTheDocument())
    expect(screen.getByText('stopped')).toBeInTheDocument()
    const runningStat = screen.getByText('Apps running').previousElementSibling
    expect(runningStat).toHaveTextContent('1')
  })

  it('suppresses the unreachable hint for a stopped compose sidecar', async () => {
    mockApps([
      {
        ...baseApp,
        appId: 'primes-go',
        source: 'compose',
        composeProject: 'saga',
        sidecarReachable: false,
        health: 'unknown',
        runTemplate: '',
        appStatus: 'stopped',
        daprdStatus: 'stopped',
      },
    ])
    renderAt()
    await waitFor(() => expect(screen.getByText('primes-go')).toBeInTheDocument())
    expect(screen.queryByTitle(/publish the daprd HTTP port/i)).not.toBeInTheDocument()
  })

  it('renders app-down and orphaned states with tooltips', async () => {
    mockApps([
      { ...baseApp, appId: 'appdown', appStatus: 'stopped', daprdStatus: 'running' },
      {
        ...baseApp,
        appId: 'ghost',
        appPid: 0,
        appStatus: 'stopped',
        daprdStatus: 'running',
        sidecarOrphaned: true,
      },
    ])
    renderAt()
    await waitFor(() => expect(screen.getByText('appdown')).toBeInTheDocument())
    expect(screen.getByText('app down')).toBeInTheDocument()
    expect(screen.getByText('orphaned')).toBeInTheDocument()
    expect(screen.getByTitle('app process is not running')).toBeInTheDocument()
    expect(screen.getByTitle('sidecar has no supervising dapr CLI and no app — safe to stop')).toBeInTheDocument()
  })

  it('counts amber states (app down, orphaned) as Unhealthy in the stat cards', async () => {
    mockApps([
      { ...baseApp, appId: 'ok1', appStatus: 'running', daprdStatus: 'running' },
      { ...baseApp, appId: 'appdown', appStatus: 'stopped', daprdStatus: 'running' },
      { ...baseApp, appId: 'ghost', appPid: 0, appStatus: 'stopped', daprdStatus: 'running', sidecarOrphaned: true },
    ])
    renderAt()
    await waitFor(() => expect(screen.getByText('ok1')).toBeInTheDocument())
    expect(screen.getByText('Healthy').previousElementSibling).toHaveTextContent('1')
    expect(screen.getByText('Unhealthy').previousElementSibling).toHaveTextContent('2')
  })

  it('renders the stopped row with the grey off LED', async () => {
    mockApps([
      { ...baseApp, appId: 'halted', health: 'unknown', appStatus: 'stopped', daprdStatus: 'stopped' },
    ])
    renderAt()
    await waitFor(() => expect(screen.getByText('halted')).toBeInTheDocument())
    const badge = screen.getByText('stopped').closest('.health')
    expect(badge?.querySelector('.led')).toHaveClass('off')
  })

  it('keeps the unreachable hint for an unreachable but running compose sidecar', async () => {
    mockApps([
      {
        ...baseApp,
        appId: 'primes-go',
        source: 'compose',
        composeProject: 'saga',
        sidecarReachable: false,
        health: 'unknown',
        appStatus: 'running',
        daprdStatus: 'running',
      },
    ])
    renderAt()
    await waitFor(() => expect(screen.getByText('primes-go')).toBeInTheDocument())
    expect(screen.getByTitle(/publish the daprd HTTP port/i)).toBeInTheDocument()
  })

  it('shows the container-posture tooltip for an unreachable compose sidecar', async () => {
    window.__DASH_CAPABILITIES__ = {
      lifecycle: false,
      controlPlane: false,
      logs: true,
      workflows: true,
      mode: 'compose',
      containerPosture: true,
    }
    try {
      mockApps([
        {
          ...baseApp,
          appId: 'primes-go',
          source: 'compose',
          composeProject: 'saga',
          sidecarReachable: false,
          health: 'unknown',
          appStatus: 'running',
          daprdStatus: 'running',
        },
      ])
      renderAt()
      await waitFor(() => expect(screen.getByText('primes-go')).toBeInTheDocument())
      expect(
        screen.getByTitle('sidecar unreachable — the dashboard and this app must share a Docker network'),
      ).toBeInTheDocument()
    } finally {
      delete window.__DASH_CAPABILITIES__
    }
  })

  it('flags a contract app whose own status the sidecar cannot show', async () => {
    window.__DASH_CAPABILITIES__ = {
      lifecycle: false, controlPlane: false, logs: false, workflows: true,
      mode: 'compose', containerPosture: true,
    }
    try {
      mockApps([
        { ...baseApp, appId: 'wfapp', source: 'compose', health: 'healthy', sidecarReachable: true,
          daprHttpBaseUrl: 'http://daprd:3500', appStatus: undefined, daprdStatus: undefined },
        { ...baseApp, appId: 'orders', source: 'compose', health: 'healthy', sidecarReachable: true,
          daprHttpBaseUrl: 'http://orders:3500', appStatus: 'running', daprdStatus: undefined },
      ])
      renderAt()
      await waitFor(() => expect(screen.getByText('wfapp')).toBeInTheDocument())
      const hinted = screen.getAllByTitle(/sidecar is healthy; the app's own status can't be observed/i)
      expect(hinted).toHaveLength(1)
      expect(hinted[0]).toHaveTextContent('ⓘ')
    } finally {
      delete window.__DASH_CAPABILITIES__
    }
  })

  it('shows the global Clear inactive button with the stopped count', async () => {
    mockApps([{ ...baseApp }, stoppedApp])
    renderAt()
    expect(await screen.findByRole('button', { name: /clear inactive · 1/i })).toBeInTheDocument()
  })

  it('hides the Clear inactive button when nothing is stopped', async () => {
    mockApps([{ ...baseApp }])
    renderAt()
    await screen.findByText('order') // list rendered
    expect(screen.queryByRole('button', { name: /clear inactive/i })).not.toBeInTheDocument()
  })

  it('confirms then POSTs clear-inactive', async () => {
    mockApps([{ ...baseApp }, stoppedApp])
    let hit = false
    server.use(
      http.post('/api/apps/clear-inactive', () => {
        hit = true
        return HttpResponse.json({ cleared: 1 })
      }),
    )
    renderAt()
    await userEvent.click(await screen.findByRole('button', { name: /clear inactive · 1/i }))
    // ConfirmDialog confirm button
    await userEvent.click(await screen.findByRole('button', { name: /^clear inactive$/i }))
    await waitFor(() => expect(hit).toBe(true))
  })

  it('shows a per-row Remove only for stopped rows and DELETEs it', async () => {
    mockApps([{ ...baseApp }, stoppedApp])
    let deleted = ''
    server.use(
      http.delete('/api/apps/:key', ({ params }) => {
        deleted = String(params.key)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    renderAt()
    const rows = await screen.findAllByRole('row')
    // Exactly one row (the stopped one) exposes a Remove button.
    const removeButtons = screen.getAllByRole('button', { name: /^remove\b/i })
    expect(removeButtons).toHaveLength(1)
    await userEvent.click(removeButtons[0])
    // Scope to the confirm dialog: it has its own "Remove" button, distinct
    // from the row's trigger button that is still rendered behind it.
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(within(dialog).getByRole('button', { name: /^remove$/i }))
    await waitFor(() => expect(deleted).toBe('orders'))
    expect(rows.length).toBeGreaterThan(0)
    expect(trackAction).toHaveBeenCalledWith('app_remove', expect.objectContaining({ scope: 'list' }))
  })
})
