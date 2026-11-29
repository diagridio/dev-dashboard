import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { useApp } from '../hooks/useApps'
import { ConfirmDialog } from '../components/ConfirmDialog'
import { useAppAction, useAppForget, type AppTarget, type AppLifecycleAction } from '../hooks/useAppAction'
import type { AppDetail as AppDetailType } from '../types/api'
import { copyText } from '../lib/clipboard'
import { appDisplayState } from '../lib/appDisplayState'
import { ledClass, runtimeSwatch } from '../lib/runtimeSwatch'
import { useToast } from '../lib/toast'
import { useDocumentTitle } from '../lib/useDocumentTitle'
import { appKey } from '../lib/appKey'
import { formatUptime, useNow } from '../lib/uptime'
import { getCapabilities } from '../lib/capabilities'
import { modeLabel } from '../lib/modeLabel'
import { trackAction } from '../lib/telemetry'
import { useAppTelemetry } from '../hooks/useAppTelemetry'

// ---------- content ----------

function AppDetailContent({ app }: { app: AppDetailType }) {
  const navigate = useNavigate()
  const { toast, toastNode } = useToast()
  useAppTelemetry(app)

  useDocumentTitle(appKey(app))

  const caps = getCapabilities()

  const copyPath = (path: string) => {
    copyText(path)
    toast.show('Path copied')
  }

  const key = appKey(app)
  const hasContainerName = key !== app.appId
  const hasLabel = !hasContainerName && !!app.label && app.label !== app.appId

  const appPidDisplay = !app.metadataOk ? 'unknown' : app.appPid ? String(app.appPid) : '—'
  const isCompose = app.source === 'compose'
  const isTestcontainers = app.source === 'testcontainers'
  const unreachable = isCompose && app.sidecarReachable === false && app.daprdStatus !== 'stopped'
  const containerPosture = caps.containerPosture === true
  // An env-contract app (compose or Aspire container posture) is known only by
  // its sidecar addresses: there is no container, PID, log file or host path
  // to show, and its app status is only what the sidecar network can observe.
  const isContract = containerPosture && !!app.daprHttpBaseUrl

  const now = useNow()
  const appRunning = app.appStatus === 'running'
  const daprdRunning = app.daprdStatus === 'running'

  const action = useAppAction(key)
  const [confirm, setConfirm] = useState<{
    title: string
    body?: string
    label: string
    danger: boolean
    run: () => void
  } | null>(null)
  const runAction = (target: AppTarget, act: AppLifecycleAction, what: string) => {
    const actLabel = act.charAt(0).toUpperCase() + act.slice(1)
    setConfirm({
      title: `${actLabel} ${what}?`,
      label: actLabel,
      danger: act === 'stop',
      run: () =>
        action.mutate(
          { target, action: act },
          {
            onError: (e) => toast.show(e instanceof Error ? e.message : 'Action failed'),
            onSuccess: () => {
              // A stopped orphan records nothing and vanishes from discovery, so
              // this page would dead-end on "App not found" — return to the list.
              if (orphaned && act === 'stop') navigate('/')
            },
          },
        ),
    })
  }
  const appStopped = app.appStatus === 'stopped'
  const daprdStopped = app.daprdStatus === 'stopped'
  const anyRunning = appRunning || daprdRunning
  const allStopped = (appStopped || daprdStopped) && !appRunning && !daprdRunning
  const busy = action.isPending
  // An orphaned sidecar has nothing re-runnable: Stop is the only action.
  const orphaned = !!app.sidecarOrphaned
  // Fully stopped instances (standalone, Aspire ghosts, and compose) exist
  // only as suppressible dashboard state; offer removing them from the list
  // — nothing is deleted from Docker.
  const removable = appStopped && daprdStopped
  const forget = useAppForget(key)
  const removeFromList = () => {
    setConfirm({
      title: `Remove "${app.appId}" from the list?`,
      body: 'It will be hidden until it runs again or the dashboard restarts. Nothing is deleted from Docker.',
      label: 'Remove',
      danger: true,
      run: () => {
        trackAction('app_remove', { source: app.source, scope: 'detail' })
        forget.mutate(undefined, {
          onError: (e) => toast.show(e instanceof Error ? e.message : 'Remove failed'),
          onSuccess: () => navigate('/'),
        })
      },
    })
  }

  // dapr run supervises app + daprd together; sidecar actions act on the
  // whole instance (see lifecycle manager funneling). Compose and Aspire
  // keep per-target semantics.
  const daprdTarget: AppTarget = isCompose || app.isAspire ? 'daprd' : 'all'
  const daprdWhat =
    isCompose || app.isAspire
      ? `sidecar of "${app.appId}"`
      : `"${app.appId}" (dapr run manages app + sidecar together)`

  const statusCell = (status?: string) =>
    status ? (
      <span className="health">
        <span className={`led ${ledClass(status === 'running' ? 'healthy' : 'unknown')}`} /> {status}
      </span>
    ) : (
      <span className="faint">—</span>
    )

  const uptimeCell = (running: boolean, startedAt?: string) => {
    const text = running && startedAt ? formatUptime(startedAt, now) : null
    return text ? <span>{text}</span> : <span className="faint">—</span>
  }

  const panelActions = (target: AppTarget, status: string | undefined, what: string) => {
    if (!caps.lifecycle || isTestcontainers) return null
    return (
      <span style={{ marginLeft: 'auto', display: 'flex', gap: 6 }}>
        {status === 'running' && (
          <>
            {isCompose && (
              <button className="btn ghost" disabled={busy} onClick={() => runAction(target, 'restart', what)}>
                Restart
              </button>
            )}
            <button className="btn danger" disabled={busy} onClick={() => runAction(target, 'stop', what)}>
              Stop
            </button>
          </>
        )}
        {/* Restart and Start are Compose-only: they only work reliably for
            containers driven by the runtime. dapr-run/Aspire panels show Stop
            only. */}
        {status === 'stopped' && isCompose && (
          <button className="btn ghost" disabled={busy} onClick={() => runAction(target, 'start', what)}>
            Start
          </button>
        )}
      </span>
    )
  }

  return (
    <div className="page">
      {/* Breadcrumbs */}
      <div className="crumbs">
        <Link to="/">Applications</Link>
        <span className="sep">/</span>
        <span className="cur">{key}</span>
      </div>

      {/* Page header */}
      <div className="phead">
        <div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
            <h1>{app.appId}</h1>
            {(() => {
              const state = appDisplayState(app)
              return (
                <span className="health" title={state.hint}>
                  <span className={`led ${state.led}`} /> {state.label}
                </span>
              )
            })()}
            <span className="lang">
              <span className="sw" style={{ background: runtimeSwatch(app.runtime) }} />
              {app.runtime}
            </span>
          </div>
          {hasContainerName ? (
            <div className="sub mono">{key}</div>
          ) : (
            hasLabel && <div className="sub mono">{app.label}</div>
          )}
        </div>
        <div style={{ display: 'flex', gap: 8 }}>
          {caps.lifecycle && !isTestcontainers && anyRunning && (
            <>
              {isCompose && (
                <button
                  className="btn ghost"
                  disabled={busy}
                  onClick={() => runAction('all', 'restart', `"${app.appId}" (app + sidecar)`)}
                >
                  Restart
                </button>
              )}
              <button
                className="btn danger"
                disabled={busy}
                onClick={() => runAction('all', 'stop', `"${app.appId}" (app + sidecar)`)}
              >
                Stop
              </button>
            </>
          )}
          {caps.lifecycle && removable && (
            <button className="btn ghost" disabled={busy || forget.isPending} onClick={removeFromList}>
              Remove from list
            </button>
          )}
          {caps.lifecycle && isCompose && allStopped && (
            <button
              className="btn ghost"
              disabled={busy}
              onClick={() => runAction('all', 'start', `"${app.appId}" (app + sidecar)`)}
            >
              Start
            </button>
          )}
          <button className="tbtn" onClick={() => navigate('/')}>← Back</button>
          {caps.logs && (
            <Link className="tbtn" to={`/logs?app=${key}&source=daprd`}>View logs</Link>
          )}
        </div>
      </div>

      {/* Metadata unavailable note */}
      {unreachable ? (
        containerPosture ? (
          <div className="hint">
            sidecar unreachable — make sure the dashboard and{' '}
            <span className="mono">{app.appId}</span>&apos;s sidecar are on the same Docker
            network, and that <span className="mono">DEVDASHBOARD_APP_*_DAPR_HTTP</span> uses
            the service name that owns the network namespace
          </div>
        ) : app.sidecarHint ? (
          <div className="hint">sidecar unreachable — {app.sidecarHint}</div>
        ) : (
          <div className="hint">
            sidecar unreachable — publish the daprd HTTP port (e.g. <span className="mono">3500:3500</span>) in
            your compose file to enable health &amp; metadata
          </div>
        )
      ) : (
        !app.metadataOk && <div className="hint">metadata unavailable — showing process-scan data only</div>
      )}
      {app.isAspire && (appStopped || daprdStopped) && (
        <div className="hint">Managed by Aspire — restart it from the Aspire dashboard.</div>
      )}
      {app.sidecarOrphaned && (
        <div className="hint">
          Orphaned sidecar — this daprd has no supervising dapr CLI and its app is gone. Stopping it is safe.
        </div>
      )}
      {caps.lifecycle && app.source === 'standalone' && !app.isAspire && !orphaned && anyRunning && (
        <div className="hint">
          Started with <span className="mono">dapr run</span> — restart and start it from your terminal.
        </div>
      )}

      {/* Two-column: Application + Dapr sidecar */}
      <div className="twocol">
        {/* Application panel */}
        <div className="panel">
          <div className="ph" style={{ display: 'flex', alignItems: 'center' }}>
            <span className="ic" style={{ background: 'var(--surface-2)', color: 'var(--accent-fg)' }}>A</span>
            Application
            {panelActions('app', app.appStatus, `application "${app.appId}"`)}
          </div>
          <div className="kv">
            <div className="kk">Status</div>
            <div className="vv">
              {isContract && !app.appStatus ? (
                <span
                  className="faint"
                  title="The app has no port the dashboard can probe and no connected workflow worker, so its process status can't be seen from the dashboard's container"
                >
                  not observable
                </span>
              ) : (
                statusCell(app.appStatus)
              )}
            </div>

            {!isContract && (
              <>
                <div className="kk">Uptime</div>
                <div className="vv mono">{uptimeCell(appRunning, app.appStartedAt)}</div>
              </>
            )}

            <div className="kk">Runtime</div>
            <div className="vv">{app.runtime || <span className="faint">—</span>}</div>

            <div className="kk">Mode</div>
            <div className="vv">{modeLabel(app)}</div>

            <div className="kk">App port</div>
            <div className="vv mono">{app.appPort || <span className="faint">—</span>}</div>

            <div className="kk">App protocol</div>
            <div className="vv mono">{app.appProtocol || <span className="faint">—</span>}</div>

            {isContract ? null : isCompose ? (
              <>
                <div className="kk">Container</div>
                <div className="vv mono">{app.appContainerName || <span className="faint">—</span>}</div>

                <div className="kk">Container ID</div>
                <div className="vv mono">{app.appContainerId ? app.appContainerId.slice(0, 12) : <span className="faint">—</span>}</div>

                <div className="kk">Compose project</div>
                <div className="vv mono">{app.composeProject || <span className="faint">—</span>}</div>
              </>
            ) : (
              <>
                <div className="kk">App PID</div>
                <div className="vv mono">{appPidDisplay}</div>

                {isTestcontainers ? (
                  <>
                    <div className="kk">Session</div>
                    <div className="vv mono" title={app.testcontainersSession}>
                      {app.testcontainersSession ? app.testcontainersSession.slice(0, 8) : <span className="faint">—</span>}
                    </div>
                  </>
                ) : (
                  <>
                    <div className="kk">CLI PID</div>
                    <div className="vv mono">{app.cliPid || <span className="faint">—</span>}</div>
                  </>
                )}
              </>
            )}

            {!isContract && (
              <>
                <div className="kk">Command</div>
                <div className="vv mono">{app.command || <span className="faint">—</span>}</div>
              </>
            )}
          </div>
        </div>

        {/* Dapr sidecar panel */}
        <div className="panel">
          <div className="ph" style={{ display: 'flex', alignItems: 'center' }}>
            <span className="ic" style={{ background: 'var(--dapr)', color: '#fff' }}>d</span>
            Dapr sidecar (daprd)
            {panelActions(daprdTarget, app.daprdStatus, daprdWhat)}
          </div>
          <div className="kv">
            <div className="kk">Status</div>
            <div className="vv">
              {isContract && !app.daprdStatus
                ? statusCell(app.sidecarReachable === false ? 'unreachable' : 'running')
                : statusCell(app.daprdStatus)}
            </div>

            {!isContract && (
              <>
                <div className="kk">Uptime</div>
                <div className="vv mono">{uptimeCell(daprdRunning, app.daprdStartedAt)}</div>
              </>
            )}

            <div className="kk">Runtime ver.</div>
            <div className="vv mono">{app.runtimeVersion || <span className="faint">—</span>}</div>

            {isContract ? (
              <>
                <div className="kk">Sidecar HTTP</div>
                <div className="vv mono">{app.daprHttpBaseUrl}</div>

                <div className="kk">Sidecar gRPC</div>
                <div className="vv mono">
                  {app.daprGrpcAddr ? (
                    app.daprGrpcTls ? `${app.daprGrpcAddr} · TLS` : app.daprGrpcAddr
                  ) : (
                    <span className="faint">—</span>
                  )}
                </div>
              </>
            ) : (
              <>
                <div className="kk">HTTP port</div>
                <div className="vv mono">{app.httpPort || <span className="faint">—</span>}</div>

                <div className="kk">gRPC port</div>
                <div className="vv mono">{app.grpcPort || <span className="faint">—</span>}</div>

                <div className="kk">Metrics port</div>
                <div className="vv mono"><span className="faint">—</span></div>
              </>
            )}

            {isContract ? null : isCompose || isTestcontainers ? (
              <>
                <div className="kk">Container</div>
                <div className="vv mono">{app.daprdContainerName || <span className="faint">—</span>}</div>
              </>
            ) : (
              <>
                <div className="kk">daprd PID</div>
                <div className="vv mono">{app.daprdPid || <span className="faint">—</span>}</div>
              </>
            )}

            <div className="kk">Placement</div>
            <div className="vv">
              {app.placement ? (
                <span className="health">
                  <span className="led ok" /> connected
                </span>
              ) : (
                <span className="faint">—</span>
              )}
            </div>
          </div>
        </div>
      </div>

      {/* Paths panel — env-contract apps have no host paths to show */}
      {!isContract && (
      <div className="panel paths">
        <div className="ph">
          Paths <span className="faint" style={{ fontWeight: 400, fontSize: 11 }}>— click any path to copy</span>
        </div>
        <div className="kv">
          <div className="kk">Resources</div>
          {app.resourcePaths && app.resourcePaths.length === 1 ? (
            <div
              className="vv mono"
              data-cy="copy-path"
              title="Click to copy"
              onClick={() => copyPath(app.resourcePaths![0])}
            >
              {app.resourcePaths[0]}
            </div>
          ) : app.resourcePaths && app.resourcePaths.length > 1 ? (
            <div className="vv mono" style={{ flexDirection: 'column', alignItems: 'flex-start', gap: 2 }}>
              {app.resourcePaths.map((p, i) => (
                <div
                  key={i}
                  data-cy="copy-path"
                  title="Click to copy"
                  style={{ cursor: 'copy', width: '100%' }}
                  onClick={() => copyPath(p)}
                >
                  {p}
                </div>
              ))}
            </div>
          ) : (
            <div className="vv mono"><span className="faint">—</span></div>
          )}

          <div className="kk">Config</div>
          {app.configPath ? (
            <div
              className="vv mono"
              data-cy="copy-path"
              title="Click to copy"
              onClick={() => copyPath(app.configPath)}
            >
              {app.configPath}
            </div>
          ) : (
            <div className="vv mono"><span className="faint">—</span></div>
          )}

          <div className="kk">App log</div>
          {app.appLogPath ? (
            <div
              className="vv mono"
              data-cy="copy-path"
              title="Click to copy"
              onClick={() => copyPath(app.appLogPath)}
            >
              {app.appLogPath}
            </div>
          ) : (
            <div className="vv mono"><span className="faint">—</span></div>
          )}

          <div className="kk">daprd log</div>
          {app.daprdLogPath ? (
            <div
              className="vv mono"
              data-cy="copy-path"
              title="Click to copy"
              onClick={() => copyPath(app.daprdLogPath)}
            >
              {app.daprdLogPath}
            </div>
          ) : (
            <div className="vv mono"><span className="faint">—</span></div>
          )}
        </div>
      </div>
      )}

      {/* Enabled features (preserved data, not in mock layout but present in data) */}
      {app.enabledFeatures && app.enabledFeatures.length > 0 && (
        <div className="panel" style={{ marginTop: 14 }}>
          <div className="ph">Enabled features</div>
          <div className="kv">
            <div className="kk">Features</div>
            <div className="vv">{app.enabledFeatures.join(', ')}</div>
          </div>
        </div>
      )}

      {/* Loaded components */}
      <div className="sec-title">
        Loaded components{' '}
        <span className="faint" style={{ textTransform: 'none', letterSpacing: 0 }}>
          — from /v1.0/metadata
        </span>
      </div>
      <div className="panel">
        <div className="compchips">
          {app.components && app.components.length > 0 ? (
            app.components.map((c) => (
              <Link
                key={c.name}
                className="chip k"
                to={`/components/${c.name}`}
              >
                {c.name} <span className="muted">{c.type}</span>
              </Link>
            ))
          ) : (
            <span className="faint">No components loaded</span>
          )}
        </div>
      </div>

      {/* Loaded HTTP endpoints — only when the sidecar reports any */}
      {app.httpEndpoints && app.httpEndpoints.length > 0 && (
        <>
          <div className="sec-title">
            Loaded HTTP endpoints{' '}
            <span className="faint" style={{ textTransform: 'none', letterSpacing: 0 }}>
              — from /v1.0/metadata
            </span>
          </div>
          <div className="panel">
            <div className="compchips">
              {app.httpEndpoints.map((e) => (
                <Link key={e.name} className="chip k" to={`/http-endpoints/${encodeURIComponent(e.name)}`}>
                  {e.name}
                </Link>
              ))}
            </div>
          </div>
        </>
      )}

      <ConfirmDialog
        open={confirm !== null}
        title={confirm?.title ?? ''}
        confirmLabel={confirm?.label ?? ''}
        danger={confirm?.danger}
        onConfirm={() => {
          confirm?.run()
          setConfirm(null)
        }}
        onCancel={() => setConfirm(null)}
      >
        {confirm?.body && <p style={{ margin: 0, color: 'var(--muted)', fontSize: 14 }}>{confirm.body}</p>}
      </ConfirmDialog>

      {toastNode}
    </div>
  )
}

export function AppDetail() {
  const { appId } = useParams<{ appId: string }>()
  const { data: app, isLoading, isError } = useApp(appId ?? '')

  if (isLoading) {
    return (
      <div className="page">
        <p className="muted">Loading…</p>
      </div>
    )
  }

  if (isError || !app) {
    return (
      <div className="page">
        <p className="err">App not found or failed to load.</p>
        <Link className="tbtn" to="/">← Back to applications</Link>
      </div>
    )
  }

  return <AppDetailContent app={app} />
}
