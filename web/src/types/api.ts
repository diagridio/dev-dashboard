/** Health status of a Dapr application instance */
export type HealthStatus = 'healthy' | 'starting' | 'unhealthy' | 'unknown'

/** Per-target process status; absent = unknown */
export type ProcStatus = 'running' | 'stopped'

/**
 * Summary fields returned in GET /api/apps (list).
 * Mirrors the Go Instance JSON keys for the list view.
 */
export interface AppSummary {
  appId: string
  /** routing identity: container name for compose apps, appId otherwise */
  instanceKey?: string
  health: HealthStatus
  runtime: string
  /** true when the app is .NET Aspire-managed (started by the Aspire host, not a run template) */
  isAspire?: boolean
  /** display name from the Aspire AppHost; defaults to appId, so it may be identical (Aspire apps only) */
  label?: string
  /** org.testcontainers.sessionId grouping one Testcontainers run (source === 'testcontainers' only) */
  testcontainersSession?: string
  /** per-app Dapr namespace assigned by the Aspire AppHost (Aspire apps only) */
  namespace?: string
  /** discovery source: process table, docker compose, aspire env contract, or testcontainers */
  source?: 'standalone' | 'compose' | 'aspire' | 'testcontainers'
  /** compose project name (source === 'compose' only) */
  composeProject?: string
  /** false when a compose sidecar's HTTP port is not published to the host */
  sidecarReachable?: boolean
  /** why a compose sidecar isn't reachable, naming the port and service to publish; absent otherwise */
  sidecarHint?: string
  /** daprd HTTP base URL for env-contract apps (container posture); absent otherwise */
  daprHttpBaseUrl?: string
  /** daprd gRPC host:port for env-contract apps (container posture); absent otherwise */
  daprGrpcAddr?: string
  /** true when the dashboard dials daprGrpcAddr with TLS */
  daprGrpcTls?: boolean
  httpPort: number
  grpcPort: number
  appPort: number
  /** app channel protocol reported by daprd (http, grpc, https, ...) */
  appProtocol?: string
  daprdPid: number
  appPid: number
  cliPid: number
  /** lifecycle status of the app process/container; absent = unknown */
  appStatus?: ProcStatus
  /** lifecycle status of the daprd process/container; absent = unknown */
  daprdStatus?: ProcStatus
  /** RFC3339 start time of the app process/container ("" while stopped) */
  appStartedAt?: string
  /** RFC3339 start time of the daprd process/container ("" while stopped) */
  daprdStartedAt?: string
  /** true when a standalone daprd has no supervising dapr CLI and no live app */
  sidecarOrphaned?: boolean
  age: string
  created: string
  runTemplate: string
  components?: { name: string; type: string; version?: string }[]
  /** HTTPEndpoint resources the sidecar reports in /v1.0/metadata. */
  httpEndpoints?: { name: string }[]
}

/**
 * Full detail returned by GET /api/apps/:id.
 * Extends AppSummary with additional fields available in the detail view.
 */
export interface AppDetail extends AppSummary {
  resourcePaths: string[]
  configPath: string
  appLogPath: string
  daprdLogPath: string
  command: string
  runtimeVersion: string
  metadataOk: boolean
  composeService?: string
  daprdContainerId?: string
  daprdContainerName?: string
  appContainerId?: string
  appContainerName?: string
  enabledFeatures?: string[]
  actors?: { type: string; count: number }[]
  subscriptions?: { pubsubName: string; topic: string; [key: string]: unknown }[]
  placement?: string
}
