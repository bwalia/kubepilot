/**
 * KubePilot API client — typed wrappers around the Go backend REST API.
 * All requests target /api/v1/* which is proxied to the Go server in dev,
 * or served directly by the embedded Go dashboard server in production.
 */
import axios from "axios";
import { CLUSTER_HEADER, getSelectedCluster, setSelectedCluster } from "@/lib/clusterSelection";
import { LOGIN_HEADER, redirectToLogin } from "@/lib/authRedirect";

const BASE = "/api/v1";

const http = axios.create({ baseURL: BASE, timeout: 180_000 });

// Every request names the cluster this tab selected; the server answers from
// that cluster without changing anyone else's.
http.interceptors.request.use((config) => {
  const cluster = getSelectedCluster();
  if (cluster) config.headers.set(CLUSTER_HEADER, cluster);
  return config;
});

// A cluster removed on the server (or by another tab) answers 409. Fall back
// to the default rather than leaving every panel in an error state.
http.interceptors.response.use(undefined, (err) => {
  if (err?.response?.status === 409 && err.config?.headers?.get?.(CLUSTER_HEADER)) {
    setSelectedCluster("");
  }
  // Signed out (OpsAPI login): go to the sign-in page.
  if (err?.response?.status === 401) {
    redirectToLogin(err.response.headers?.[LOGIN_HEADER]);
  }
  return Promise.reject(err);
});

// ─────────────────────────────────────────
// Types mirroring Go backend structs
// ─────────────────────────────────────────

export interface PodSummary {
  Name: string;
  Namespace: string;
  Phase: string;
  Reason: string;
  NodeName: string;
  Restarts: number;
  Ready: boolean;
  Uptime: string;
}

export interface DeploymentSummary {
  Name: string;
  Namespace: string;
  Replicas: number;
  ReadyReplicas: number;
  AvailableReplicas: number;
  Image: string;
}

export interface NodeSummary {
  Name: string;
  Ready: boolean;
  MemoryPressure: boolean;
  DiskPressure: boolean;
  PIDPressure: boolean;
  CPUCapacity: string;
  MemoryCapacity: string;
  KubeletVersion: string;
  OSImage?: string;
  KernelVersion?: string;
  Architecture?: string;
  ContainerRuntime?: string;
  // Vendor + model, e.g. "HP ProLiant DL380 Gen9" (node agent annotation or
  // cloud instance type); empty when the node was never annotated.
  Hardware?: string;
  Serial?: string;
  // Every kubepilot.io/hw.* annotation the node agent published, keyed without
  // the prefix ("cpu", "memory", "disks", ...). Untyped on purpose: the agent
  // can publish a new fact without a change here.
  HardwareInfo?: Record<string, string>;
  InternalIP: string;
  IPs?: string[];
  LANIPs?: string[];
  WANIPs?: string[];
  TunnelIPs?: string[];
  Roles?: string[];
  ControlPlane?: boolean;
  Labels?: Record<string, string>;
  Unschedulable: boolean;
}

export interface KubeEvent {
  reason: string;
  message: string;
  type: string;
  count: number;
  first_seen: string;
  last_seen: string;
  involved_object: {
    kind: string;
    name: string;
    namespace: string;
  };
  source: string;
}

export interface EventListResponse {
  items: KubeEvent[];
  total: number;
}

export interface TroubleshootingInsight {
  id: string;
  category: string;
  severity: string;
  title: string;
  summary: string;
  suggestions: string[];
  affected_resources?: string[];
}

export interface NodeHealthRow {
  name: string;
  ready: boolean;
  roles?: string[];
  control_plane?: boolean;
  labels?: Record<string, string>;
  cpu_capacity: string;
  memory_capacity: string;
  cpu_usage?: string;
  memory_usage?: string;
  cpu_usage_percent?: number;
  memory_usage_percent?: number;
  disk_pressure: boolean;
  memory_pressure: boolean;
  pid_pressure: boolean;
  unschedulable: boolean;
  kubelet_version: string;
  hardware?: string;
  serial?: string;
  os_image?: string;
  kernel_version?: string;
  architecture?: string;
  container_runtime?: string;
  ips?: string[];
  lan_ips?: string[];
  wan_ips?: string[];
  tunnel_ips?: string[];
}

export interface StorageClassSummary {
  name: string;
  provisioner: string;
  provisioned_bytes: number;
  bound_bytes: number;
  pv_count: number;
  pv_bound_count: number;
}

export interface ResourcePressureSummary {
  metrics_available: boolean;
  cpu_usage_percent?: number;
  memory_usage_percent?: number;
  memory_pressure_nodes: number;
  disk_pressure_nodes: number;
  pid_pressure_nodes: number;
  cpu_usage_milli?: number;
  cpu_capacity_milli?: number;
  memory_usage_bytes?: number;
  memory_capacity_bytes?: number;
  storage_usage_percent?: number;
  storage_used_bytes?: number;
  storage_capacity_bytes?: number;
  storage_source?: string;
  storage_classes?: StorageClassSummary[];
}

export interface ProblemPod {
  name: string;
  namespace: string;
  status: string;
  restarts: number;
  node: string;
  reason: string;
  age_minutes: number;
  message?: string;
}

export interface HealthSummary {
  not_ready_nodes: number;
  crashloop_pods: number;
  failed_mount_events: number;
  pending_pods: number;
  warning_events: number;
  recommended_actions: string[];
}

export interface ClusterTroubleshootingSummary {
  namespace: string;
  generated_at: string;
  health_summary: HealthSummary;
  insights: TroubleshootingInsight[];
  nodes: NodeHealthRow[];
  resource_pressure: ResourcePressureSummary;
  problem_pods: ProblemPod[];
}

export interface PodCondition {
  type: string;
  status: string;
  reason?: string;
  message?: string;
}

export interface ContainerDiag {
  name: string;
  image: string;
  ready: boolean;
  restart_count: number;
  state: string;
  state_reason: string;
  state_message: string;
  exit_code: number;
  last_terminated_reason?: string;
  ports?: number[];
}

export interface ResourceMetrics {
  cpu_request: string;
  cpu_limit: string;
  mem_request: string;
  mem_limit: string;
  cpu_usage: string;
  mem_usage: string;
}

export interface PodDiagnostics {
  name: string;
  namespace: string;
  phase: string;
  node_name: string;
  service_account: string;
  created_at: string;
  conditions: PodCondition[];
  container_statuses: ContainerDiag[];
  events: KubeEvent[];
  resource_usage?: ResourceMetrics;
  owner_chain: Array<{ kind: string; name: string; uid: string }>;
  labels: Record<string, string>;
  annotations: Record<string, string>;
  tolerations?: string[];
  node_selector?: Record<string, string>;
  volumes?: string[];
}

export interface PodDiagnosticsResponse {
  diagnostics: PodDiagnostics;
  logs: string;
}

/** One selectable cluster: a context inside a kubeconfig saved on the server. */
export interface ClusterInfo {
  id: string;
  name: string;
  context: string;
  cluster: string;
  server?: string;
  kubeconfig: string;
  /** The server default: used by Autopilot, RCA and requests that pick none. */
  default: boolean;
  /** Present only when the list was probed. */
  reachable?: boolean;
  version?: string;
  error?: string;
}

export interface ClusterList {
  default_id: string;
  clusters: ClusterInfo[];
  /** Saved kubeconfig paths that can no longer be read. */
  unavailable: { path: string; error: string }[];
  mutations: boolean;
  /** Set by add/upload: the clusters the new kubeconfig contributed. */
  added_ids?: string[];
}

export type ActionType =
  | "scale"
  | "restart"
  | "delete_pod"
  | "investigate"
  | "noop"
  | "custom_job";

export interface SuggestedAction {
  type: ActionType;
  namespace?: string;
  resource?: string;
  replicas?: number;
  command?: string;
  explanation: string;
  requires_cr_code: boolean;
}

export interface ExecuteActionResult {
  status: "executed" | "skipped";
  message: string;
}

export interface TroubleshootReport {
  PodName: string;
  Namespace: string;
  RootCause: string;
  Analysis: string;
  Actions: SuggestedAction[];
}

interface TroubleshootReportWire {
  pod_name?: string;
  namespace?: string;
  root_cause?: string;
  analysis?: string;
  actions?: SuggestedAction[];
}

export type JobStatus =
  | "pending"
  | "running"
  | "done"
  | "failed"
  | "blocked";

export interface Job {
  ID: string;
  Name: string;
  Command: string;
  Schedule: string;
  TargetEnv: string;
  ChangeID: string;
  Status: JobStatus;
  CreatedAt: string;
  LastRunAt?: string;
  LastResult: string;
  Actions: SuggestedAction[];
}

export interface SubmitJobRequest {
  name: string;
  command: string;
  schedule?: string;
  target_environment: string;
  change_id?: string;
  cr_code?: string;
}

// ─────────────────────────────────────────
// Cluster API
// ─────────────────────────────────────────

export const listPods = (namespace = ""): Promise<PodSummary[]> =>
  http.get("/clusters/pods", { params: { namespace } }).then((r) => r.data);

export const listCrashingPods = (namespace = ""): Promise<PodSummary[]> =>
  http
    .get("/clusters/crashing-pods", { params: { namespace } })
    .then((r) => r.data);

/** One pod's live consumption next to its requests/limits. CPU in millicores, memory/storage in bytes. */
export interface PodUsage {
  name: string;
  namespace: string;
  node: string;
  phase: string;
  owner_kind?: string;
  owner_name?: string;
  restarts: number;
  cpu_usage_milli: number;
  cpu_request_milli: number;
  cpu_limit_milli: number;
  mem_usage_bytes: number;
  mem_request_bytes: number;
  mem_limit_bytes: number;
  storage_used_bytes: number;
  ephemeral_used_bytes: number;
  pvc_used_bytes: number;
  pvc_capacity_bytes: number;
  ephemeral_limit_bytes?: number;
  storage_estimated?: boolean;
  pvc_count?: number;
}

export interface PodUsageReport {
  pods: PodUsage[];
  metrics_available: boolean;
  storage_stats_available: boolean;
  generated_at: string;
}

/** Pod usage for a namespace. With `top`, only pods in the top N by CPU, memory or storage. */
export const listPodUsage = (namespace = "", top?: number): Promise<PodUsageReport> =>
  http.get("/clusters/pod-usage", { params: { namespace, top } }).then((r) => r.data);

export const listDeployments = (namespace = ""): Promise<DeploymentSummary[]> =>
  http
    .get("/clusters/deployments", { params: { namespace } })
    .then((r) => r.data);

export const listNodes = (): Promise<NodeSummary[]> =>
  http.get("/clusters/nodes").then((r) => r.data);

// ── Data residency ────────────────────────────────────────────────────────────
// Where each pod physically runs (node → zone → region → country) and whether
// that satisfies its namespace's kubepilot.io/data-residency policy.

export type CountrySource = "label" | "inferred" | "unknown";
export type ResidencyStatus = "compliant" | "violation" | "unverified" | "no_policy" | "unscheduled";

export interface ResidencyNode {
  node: string;
  ready: boolean;
  control_plane: boolean;
  provider?: string;
  region?: string;
  zone?: string;
  country?: string;
  country_source: CountrySource;
  instance_type?: string;
  pod_count: number;
}

export interface ResidencyPod {
  name: string;
  namespace: string;
  owner_kind?: string;
  owner_name?: string;
  phase: string;
  node?: string;
  region?: string;
  zone?: string;
  country?: string;
  allowed?: string[];
  status: ResidencyStatus;
}

export interface ResidencyWorkload {
  namespace: string;
  kind: string;
  name: string;
  pods: number;
  nodes: string[] | null;
  zones: string[] | null;
  regions: string[] | null;
  countries: string[] | null;
  allowed?: string[];
  /** Where the app's persistent disks are — may differ from where its pods run. */
  volume_countries: string[] | null;
  volumes: number;
  unknown_volumes: number;
  status: ResidencyStatus;
}

export interface ResidencyVolume {
  namespace: string;
  claim: string;
  volume?: string;
  storage_class?: string;
  driver?: string;
  capacity?: string;
  /** Set when the data lives on one node's disk (local-path, hostPath, local). */
  node?: string;
  region?: string;
  zone?: string;
  country?: string;
  country_source: CountrySource;
  /** How the location was worked out, in words. */
  basis?: string;
  used_by: string[];
  allowed?: string[];
  status: ResidencyStatus;
}

export interface ResidencyReport {
  nodes: ResidencyNode[];
  workloads: ResidencyWorkload[];
  pods: ResidencyPod[];
  volumes: ResidencyVolume[];
  policies: Record<string, string[]>;
}

export const getResidencyReport = (namespace = ""): Promise<ResidencyReport> =>
  http.get("/clusters/residency", { params: { namespace } }).then((r) => r.data);

// A workload whose nodeSelector pins it to a given node.
export interface NodeTargetingWorkload {
  kind: string;
  name: string;
  namespace: string;
  selector: Record<string, string>;
  pods: number;
}

export const getNodeTargeting = (
  node: string
): Promise<NodeTargetingWorkload[]> =>
  http
    .get(`/clusters/nodes/${encodeURIComponent(node)}/targeting`)
    .then((r) => r.data);

export const listClusterEvents = (params?: {
  namespace?: string;
  kind?: string;
  type?: string;
  search?: string;
  sort?: "asc" | "desc";
  limit?: number;
  since?: string;
}): Promise<EventListResponse> =>
  http.get("/events", { params }).then((r) => r.data);

export const getClusterTroubleshootingSummary = (
  namespace = ""
): Promise<ClusterTroubleshootingSummary> =>
  http.get("/troubleshooting/summary", { params: { namespace } }).then((r) => r.data);

export const getPodDiagnostics = (
  namespace: string,
  pod: string,
  tailLines = 200
): Promise<PodDiagnosticsResponse> =>
  http
    .get(`/clusters/pods/${encodeURIComponent(namespace)}/${encodeURIComponent(pod)}/diagnostics`, {
      params: { tail_lines: tailLines },
    })
    .then((r) => r.data);

export const listClusters = (probe = false): Promise<ClusterList> =>
  http.get("/clusters", { params: probe ? { probe: true } : undefined }).then((r) => r.data);

export const setDefaultCluster = (id: string): Promise<ClusterList> =>
  http.post("/clusters/default", { id }).then((r) => r.data);

export const removeKubeconfig = (path: string): Promise<ClusterList> =>
  http.delete("/clusters/kubeconfigs", { params: { path } }).then((r) => r.data);

/** Saves a kubeconfig path on the server without changing the default. */
export const addClusterKubeconfig = (path: string): Promise<ClusterList> =>
  http.post("/clusters/kubeconfigs", { path, activate: false }).then((r) => r.data);

export const uploadClusterKubeconfig = async (file: File): Promise<ClusterList> => {
  const form = new FormData();
  form.append("kubeconfig", file);
  form.append("activate", "false");
  const resp = await http.post("/clusters/kubeconfigs/upload", form, {
    headers: { "Content-Type": "multipart/form-data" },
  });
  return resp.data;
};

export const uploadClusterKubeconfigBase64 = (contentBase64: string, name?: string): Promise<ClusterList> =>
  http
    .post("/clusters/kubeconfigs/base64", { content_base64: contentBase64, name, activate: false })
    .then((r) => r.data);

// ─────────────────────────────────────────
// AI API
// ─────────────────────────────────────────

export interface AIHealthStatus {
  healthy: boolean;
  model: string;
  base_url: string;
  latency_ms: number;
  error?: string;
}

// Build provenance reported by the Go backend (/api/v1/version). `version` is
// `git describe --tags`, so it reflects the current git tag of the deployment.
export interface VersionInfo {
  version: string;
  build: string;
  commit: string;
  goVersion: string;
  platform: string;
}

export const getVersion = (): Promise<VersionInfo> =>
  http.get("/version").then((r) => r.data);

export const getAIHealth = (): Promise<AIHealthStatus> =>
  http.get("/ai/health").then((r) => r.data);

export const interpretCommand = (
  command: string
): Promise<{ actions: SuggestedAction[] }> =>
  http.post("/ai/interpret", { command }).then((r) => r.data);

export const troubleshootPod = (
  namespace: string,
  pod: string
): Promise<TroubleshootReport> =>
  http.get(`/ai/troubleshoot/${namespace}/${pod}`).then((r) => {
    const wire = (r.data || {}) as TroubleshootReportWire;
    return {
      PodName: wire.pod_name ?? pod,
      Namespace: wire.namespace ?? namespace,
      RootCause: wire.root_cause ?? "",
      Analysis: wire.analysis ?? "",
      Actions: Array.isArray(wire.actions) ? wire.actions : [],
    };
  });

export const executeSuggestedAction = (
  action: SuggestedAction,
  changeId?: string,
  crCode?: string
): Promise<ExecuteActionResult> =>
  http
    .post("/ai/execute-action", {
      action,
      change_id: changeId,
      cr_code: crCode,
    })
    .then((r) => r.data);

// ─────────────────────────────────────────
// Jobs API
// ─────────────────────────────────────────

export const listJobs = (): Promise<Job[]> =>
  http.get("/jobs").then((r) => r.data);

export const getJob = (id: string): Promise<Job> =>
  http.get(`/jobs/${id}`).then((r) => r.data);

export const submitJob = (req: SubmitJobRequest): Promise<Job> =>
  http.post("/jobs", req).then((r) => r.data);

export const cancelJob = (id: string): Promise<void> =>
  http.post(`/jobs/${id}/cancel`).then(() => undefined);

// ─────────────────────────────────────────
// CR Code API
// ─────────────────────────────────────────

export const authorizeCRCode = (changeId: string, crCode: string) =>
  http.post("/crcode/authorize", { change_id: changeId, cr_code: crCode }).then((r) => r.data);

export const registerCRCode = (
  changeId: string,
  crCode: string,
  expiresAt?: string
) =>
  http
    .post("/crcode/register", { change_id: changeId, cr_code: crCode, expires_at: expiresAt })
    .then((r) => r.data);

export const revokeCRCode = (changeId: string) =>
  http.post("/crcode/revoke", { change_id: changeId }).then((r) => r.data);

// ─────────────────────────────────────────
// RCA & Anomaly types
// ─────────────────────────────────────────

export type Severity = "critical" | "high" | "medium" | "low" | "info";
export type RCAStatus = "pending" | "analyzing" | "complete" | "action_taken" | "failed";

export interface ResourceRef {
  kind: string;
  name: string;
  namespace: string;
}

export interface RootCause {
  category: string;
  summary: string;
  detail: string;
  affected_components?: string[];
}

export interface Evidence {
  source: string;
  data: string;
  relevance: string;
  timestamp: string;
}

export interface RemediationStep {
  order: number;
  action: string;
  description: string;
  command?: string;
  risk: string;
  auto_apply: boolean;
  requires_cr: boolean;
}

export interface RCAReport {
  id: string;
  timestamp: string;
  target_resource: ResourceRef;
  severity: Severity;
  root_cause: RootCause;
  evidence_chain: Evidence[];
  remediation: RemediationStep[];
  confidence: number;
  status: RCAStatus;
}

export interface Anomaly {
  id: string;
  detected_at: string;
  rule: string;
  resource: ResourceRef;
  severity: Severity;
  description: string;
  rca_report_id?: string;
}

export interface ServiceNode {
  name: string;
  namespace: string;
  pods: string[];
  healthy: boolean;
  anomalies?: string[];
}

export interface DependencyEdge {
  from: string;
  to: string;
  type: string;
  port: number;
}

export interface ServiceTopology {
  services: ServiceNode[];
  edges: DependencyEdge[];
}

  // ─────────────────────────────────────────
  // Service Graph (ArgoCD-style canvas)
  // ─────────────────────────────────────────

  export type SGNodeKind =
    | "Ingress"
    | "Service"
    | "Deployment"
    | "StatefulSet"
    | "DaemonSet"
    | "Pod";

  export interface SGPortInfo {
    name: string;
    port: number;
    target_port: string;
    protocol: string;
    node_port?: number;
  }

  export interface SGNode {
    id: string;
    kind: SGNodeKind;
    name: string;
    namespace: string;
    status: "healthy" | "degraded" | "pending" | "unknown";
    labels?: Record<string, string>;
    // service
    service_type?: string;
    ports?: SGPortInfo[];
    cluster_ip?: string;
    external_ips?: string[];
    // workload
    replicas?: number;
    ready_replicas?: number;
    image?: string;
    // pod
    phase?: string;
    ready?: boolean;
    restarts?: number;
    node_name?: string;
    // ingress
    host?: string;
    ingress_url?: string;
    tls?: boolean;
  }

  export interface SGEdge {
    from: string;
    to: string;
  }

  export interface ServiceGraph {
    namespace: string;
    nodes: SGNode[];
    edges: SGEdge[];
  }


export interface RemediationResult {
  step_index: number;
  action: string;
  success: boolean;
  output: string;
  error?: string;
  executed_at: string;
  dry_run: boolean;
}

// ─────────────────────────────────────────
// RCA & Anomaly API
// ─────────────────────────────────────────

export const listRCAReports = (params?: {
  severity?: string;
  namespace?: string;
  since?: string;
}): Promise<RCAReport[]> =>
  http.get("/rca", { params }).then((r) => r.data);

export const getRCAReport = (id: string): Promise<RCAReport> =>
  http.get(`/rca/${id}`).then((r) => r.data);

export const listAnomalies = (params?: {
  severity?: string;
  namespace?: string;
  since?: string;
}): Promise<Anomaly[]> =>
  http.get("/anomalies", { params }).then((r) => r.data);

export const getTopology = (namespace: string): Promise<ServiceTopology> =>
  http.get(`/topology/${namespace}`).then((r) => r.data);

// ─────────────────────────────────────────
// Autopilot (closed-loop self-healing) API
// ─────────────────────────────────────────

export type AutopilotMode = "off" | "dry-run" | "active";
export type AutopilotVerdict =
  | "executed"
  | "dry-run"
  | "skipped"
  | "escalated"
  | "failed";

export interface AutopilotPolicy {
  mode: AutopilotMode;
  min_confidence: number;
  allowed_actions: string[];
  max_risk: string;
  allowed_namespaces?: string[];
  blocked_namespaces: string[];
  cooldown: number; // nanoseconds (Go time.Duration)
  max_actions_per_hour: number;
}

export interface AutopilotDecision {
  time: string;
  report_id: string;
  resource: { kind: string; name: string; namespace: string };
  severity: string;
  confidence: number;
  root_cause: string;
  action?: string;
  verdict: AutopilotVerdict;
  reason: string;
  output?: string;
}

export interface AutopilotStatus {
  enabled: boolean;
  policy?: AutopilotPolicy;
  decisions: AutopilotDecision[];
  stats: Record<string, number>;
}

export const getAutopilotStatus = (limit = 50): Promise<AutopilotStatus> =>
  http.get("/autopilot", { params: { limit } }).then((r) => r.data);

export const pauseAutopilot = (): Promise<AutopilotStatus> =>
  http.post("/autopilot/pause").then((r) => r.data);

export const resumeAutopilot = (): Promise<AutopilotStatus> =>
  http.post("/autopilot/resume").then((r) => r.data);

// setAutopilotMode switches the operating mode at runtime (no restart/rebuild).
export const setAutopilotMode = (mode: AutopilotMode): Promise<AutopilotStatus> =>
  http.post("/autopilot/mode", { mode }).then((r) => r.data);

// ─────────────────────────────────────────
// OTLP Autopilot (automatic observability)
// ─────────────────────────────────────────

export type OTELAutopilotMode = "off" | "observe" | "enable";
export type OTELCapability =
  | "ebpf"
  | "auto-instr"
  | "collector-only"
  | "needs-config"
  | "unsupported";
export type OTELPlane = "cluster" | "application" | "";

export interface OTELExportConfig {
  metrics_remote_write_url?: string;
  otlp_endpoint?: string;
  otlp_insecure?: boolean;
}

export interface OTELAppCoverage {
  id: string;
  kind: string;
  name: string;
  namespace: string;
  runtime?: string;
  capability: OTELCapability;
  reason: string;
  next_step?: string;
  enabled: boolean;
  signals: string[];
  plane: "cluster" | "application";
  last_seen: string;
  service_name?: string;
  image?: string;
}

export interface OTELAutopilotStatus {
  enabled: boolean;
  policy: {
    mode: OTELAutopilotMode;
    managed_store_enabled: boolean;
    blocked_namespaces: string[];
    supported_runtimes: string[];
    export: OTELExportConfig;
    retention: number;
  };
  coverage: {
    generated_at: string;
    mode: OTELAutopilotMode;
    totals: {
      total: number;
      ebpf: number;
      auto_instr: number;
      collector_only: number;
      needs_config: number;
      unsupported: number;
      enabled: number;
    };
    apps: OTELAppCoverage[];
  };
  signals: {
    managed_store_enabled: boolean;
    metrics_count: number;
    logs_count: number;
    traces_count: number;
    export: OTELExportConfig;
    export_active: boolean;
    last_ingest_at?: string;
  };
  plans?: Array<{
    app_id: string;
    capability: OTELCapability;
    actions: string[];
    applied: boolean;
    message?: string;
  }>;
}

export const getOTELAutopilotStatus = (): Promise<OTELAutopilotStatus> =>
  http.get("/otel/autopilot").then((r) => r.data);

export const setOTELAutopilotMode = (mode: OTELAutopilotMode): Promise<OTELAutopilotStatus> =>
  http.post("/otel/autopilot/mode", { mode }).then((r) => r.data);

export const pauseOTELAutopilot = (): Promise<OTELAutopilotStatus> =>
  http.post("/otel/autopilot/pause").then((r) => r.data);

export const resumeOTELAutopilot = (): Promise<OTELAutopilotStatus> =>
  http.post("/otel/autopilot/resume").then((r) => r.data);

export const listOTELApps = (): Promise<{ apps: OTELAppCoverage[] }> =>
  http.get("/otel/apps").then((r) => r.data);

export const getOTELMetrics = (params?: { plane?: OTELPlane; service?: string; limit?: number }) =>
  http.get("/otel/metrics", { params }).then((r) => r.data);

export const getOTELLogs = (params?: { plane?: OTELPlane; service?: string; limit?: number }) =>
  http.get("/otel/logs", { params }).then((r) => r.data);

export const getOTELTraces = (params?: { plane?: OTELPlane; service?: string; limit?: number }) =>
  http.get("/otel/traces", { params }).then((r) => r.data);

export const getOTELService = (id: string) =>
  http.get(`/otel/services/${encodeURIComponent(id)}`).then((r) => r.data);

  export const getServiceGraph = (namespace: string): Promise<ServiceGraph> =>
    http
      .get("/clusters/service-graph", { params: { namespace } })
      .then((r) => r.data);

// ─────────────────────────────────────────
// Runbooks API
// ─────────────────────────────────────────

export interface Runbook {
  id: string;
  name: string;
  description: string;
  category: string;
  steps: string[];
  actions: string[];
  risk: string;
}

export interface RunbookStepResult {
  status: "ok" | "error" | "manual";
  message: string;
}

export const listRunbooks = (): Promise<Runbook[]> =>
  http.get("/runbooks").then((r) => r.data);

export const executeRunbookStep = (
  runbookId: string,
  step: number,
  params?: Record<string, string>
): Promise<{ runbook_id: string; step: number; result: RunbookStepResult }> =>
  http
    .post("/runbooks/execute", {
      runbook_id: runbookId,
      step,
      params: params || {},
    })
    .then((r) => r.data);

export const executeRemediation = (
  reportId: string,
  step: number,
  changeId?: string,
  crCode?: string
): Promise<RemediationResult> =>
  http
    .post("/remediate", {
      report_id: reportId,
      step,
      change_id: changeId,
      cr_code: crCode,
    })
    .then((r) => r.data);

// ─────────────────────────────────────────
// Kubernetes Dashboard browser types
// (PascalCase JSON to mirror the Go summary structs)
// ─────────────────────────────────────────

export interface NamespaceSummary {
  Name: string;
  Status: string;
  CreatedAt: string;
}

export interface StatefulSetSummary {
  Name: string;
  Namespace: string;
  Replicas: number;
  ReadyReplicas: number;
  Image: string;
  ServiceName: string;
}

export interface DaemonSetSummary {
  Name: string;
  Namespace: string;
  DesiredNumberScheduled: number;
  NumberReady: number;
  Image: string;
}

export interface K8sJobSummary {
  Name: string;
  Namespace: string;
  Status: string; // Complete | Failed | Active | Pending
  Completions: number;
  Succeeded: number;
  Failed: number;
  StartTime?: string;
  CompletionTime?: string;
}

export interface CronJobSummary {
  Name: string;
  Namespace: string;
  Schedule: string;
  Suspend: boolean;
  Active: number;
  LastScheduleTime?: string;
}

export interface IngressSummary {
  Name: string;
  Namespace: string;
  Host: string;
  IngressURL: string;
  TLS: boolean;
}

export interface ServiceEndpointSummary {
  name: string;
  namespace: string;
  type: string;
  cluster_ip: string;
  ports: Array<{ name: string; port: number; target_port: string; protocol: string }>;
}

export interface ConfigMapSummary {
  Name: string;
  Namespace: string;
  KeyCount: number;
}

export interface SecretSummary {
  Name: string;
  Namespace: string;
  Type: string;
  KeyCount: number;
  // Secret values are intentionally never exposed by the backend.
}

export interface PVCSummary {
  Name: string;
  Namespace: string;
  Status: string;
  StorageClass: string;
  Capacity: string;
  VolumeName: string;
  AccessModes: string[];
}

export interface StorageClassInfo {
  Name: string;
  Provisioner: string;
  ReclaimPolicy: string;
  VolumeBindingMode: string;
  AllowVolumeExpansion: boolean;
}

export interface ServerConfig {
  mutations_enabled: boolean;
}

// ─────────────────────────────────────────
// Kubernetes Dashboard browser API
// ─────────────────────────────────────────

export const listNamespaces = (): Promise<NamespaceSummary[]> =>
  http.get("/namespaces").then((r) => r.data);

export const listStatefulSets = (namespace = ""): Promise<StatefulSetSummary[]> =>
  http.get("/clusters/statefulsets", { params: { namespace } }).then((r) => r.data);

export const listDaemonSets = (namespace = ""): Promise<DaemonSetSummary[]> =>
  http.get("/clusters/daemonsets", { params: { namespace } }).then((r) => r.data);

export const listK8sJobs = (namespace = ""): Promise<K8sJobSummary[]> =>
  http.get("/clusters/jobs", { params: { namespace } }).then((r) => r.data);

export const listCronJobs = (namespace = ""): Promise<CronJobSummary[]> =>
  http.get("/clusters/cronjobs", { params: { namespace } }).then((r) => r.data);

export const listIngresses = (namespace = ""): Promise<IngressSummary[]> =>
  http.get("/clusters/ingresses", { params: { namespace } }).then((r) => r.data);

export const listServiceEndpoints = (namespace = ""): Promise<ServiceEndpointSummary[]> =>
  http.get("/clusters/services", { params: { namespace } }).then((r) => r.data);

export const listConfigMaps = (namespace = ""): Promise<ConfigMapSummary[]> =>
  http.get("/clusters/configmaps", { params: { namespace } }).then((r) => r.data);

export const listSecrets = (namespace = ""): Promise<SecretSummary[]> =>
  http.get("/clusters/secrets", { params: { namespace } }).then((r) => r.data);

export const listPVCs = (namespace = ""): Promise<PVCSummary[]> =>
  http.get("/clusters/pvcs", { params: { namespace } }).then((r) => r.data);

export const listStorageClasses = (): Promise<StorageClassInfo[]> =>
  http.get("/clusters/storageclasses").then((r) => r.data);

export const getPodLogs = (
  namespace: string,
  pod: string,
  container = "",
  tail = 200
): Promise<string> =>
  http
    .get(
      `/clusters/pods/${encodeURIComponent(namespace)}/${encodeURIComponent(pod)}/logs`,
      { params: { container, tail }, responseType: "text" }
    )
    .then((r) => r.data);

export const getResourceYAML = (
  kind: string,
  namespace: string,
  name: string
): Promise<string> =>
  http
    .get(
      `/resource/${encodeURIComponent(kind)}/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/yaml`,
      { responseType: "text" }
    )
    .then((r) => r.data);

export const getServerConfig = (): Promise<ServerConfig> =>
  http.get("/config").then((r) => r.data);

// ─────────────────────────────────────────
// Port Forward API
// ─────────────────────────────────────────

export type PortForwardKind = "pod" | "service";
export type PortForwardStatus = "active" | "stopped" | "error";

export interface PortForwardSession {
  id: string;
  kind: PortForwardKind;
  namespace: string;
  name: string;
  local_port: number;
  remote_port: number;
  address: string; // "localhost:<port>" on the server host
  proxy_path: string; // HTTP proxy path reachable via the dashboard port
  status: PortForwardStatus;
  error?: string;
  created_at: string;
}

export interface StartPortForwardRequest {
  kind: PortForwardKind;
  namespace: string;
  name: string;
  remote_port?: number; // omit/0 = auto-pick first container/service port
}

export const startPortForward = (
  req: StartPortForwardRequest
): Promise<PortForwardSession> =>
  http.post("/portforward", req).then((r) => r.data);

export const listPortForwards = (): Promise<PortForwardSession[]> =>
  http.get("/portforward").then((r) => r.data);

export const stopPortForward = (id: string): Promise<void> =>
  http.delete(`/portforward/${encodeURIComponent(id)}`).then(() => undefined);

// ── OTLP Autopilot: trace-derived service map, traces and AI insights ───────

export type OTELHealth = "healthy" | "degraded" | "critical" | "unknown";
export type OTELNodeKind = "service" | "database" | "messaging" | "external" | "clients";

export interface OTELRed {
  requests: number;
  errors: number;
  error_rate: number;
  rate_per_min: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
}

export interface OTELGraphPod {
  name: string;
  node?: string;
  phase?: string;
  reason?: string;
  ready: boolean;
  restarts: number;
  known: boolean;
}

export interface OTELGraphNode {
  id: string;
  name: string;
  kind: OTELNodeKind;
  namespace?: string;
  workload?: string;
  language?: string;
  version?: string;
  system?: string;
  pods?: OTELGraphPod[];
  stats: OTELRed;
  baseline?: OTELRed;
  health: OTELHealth;
  operations?: Array<OTELRed & { name: string }>;
  top_errors?: string[];
  insight_id?: string;
}

export interface OTELGraphEdge {
  id: string;
  source: string;
  target: string;
  protocol?: string;
  stats: OTELRed;
  baseline?: OTELRed;
  health: OTELHealth;
}

export interface OTELServiceGraph {
  generated_at: string;
  from: string;
  to: string;
  window: string;
  span_count: number;
  trace_count: number;
  nodes: OTELGraphNode[];
  edges: OTELGraphEdge[];
}

export interface OTELTraceSummary {
  trace_id: string;
  root_service: string;
  root_name: string;
  start: string;
  duration_ms: number;
  span_count: number;
  error_count: number;
  services: string[];
  error?: string;
}

export interface OTELSpan {
  trace_id: string;
  span_id: string;
  parent_id?: string;
  name: string;
  service?: string;
  status?: string;
  status_message?: string;
  kind?: string;
  duration: number; // nanoseconds
  labels?: Record<string, string>;
  timestamp: string;
}

export interface OTELLogRecord {
  timestamp: string;
  severity?: string;
  body: string;
  labels?: Record<string, string>;
  service?: string;
}

export interface OTELTraceDetail extends OTELTraceSummary {
  spans: OTELSpan[];
  logs?: OTELLogRecord[];
}

export interface OTELInsight {
  id: string;
  kind: "error_spike" | "latency_regression" | "new_error";
  status: "open" | "resolved";
  severity: "critical" | "high" | "medium";
  title: string;
  summary: string;
  node_id: string;
  service: string;
  namespace?: string;
  workload?: string;
  root_cause_node?: string;
  caller?: string;
  cause_path?: string[];
  affected?: string[];
  signals: Array<{ label: string; current: string; baseline: string }>;
  errors?: string[];
  trace_ids?: string[];
  pods?: OTELGraphPod[];
  first_seen: string;
  last_seen: string;
  resolved_at?: string;
  ai: {
    status: "pending" | "running" | "done" | "failed" | "unavailable";
    summary?: string;
    root_cause?: string;
    impact?: string;
    confidence?: number;
    next_steps?: string[];
    commands?: string[];
    model?: string;
    error?: string;
    generated_at?: string;
    attempts?: number;
  };
}

// The OTLP endpoints may send null for empty lists (older servers); normalise
// here so components can always map/filter.
const arr = <T,>(v: T[] | null | undefined): T[] => (Array.isArray(v) ? v : []);

export const getOTELServiceGraph = (params: { window?: string; namespace?: string }): Promise<OTELServiceGraph> =>
  http.get("/otel/servicegraph", { params }).then((r) => ({
    ...r.data,
    nodes: arr<OTELGraphNode>(r.data?.nodes).map((n) => ({ ...n, pods: arr(n.pods), operations: arr(n.operations), top_errors: arr(n.top_errors) })),
    edges: arr<OTELGraphEdge>(r.data?.edges),
  }));

export const getOTELTraceSummaries = (params: {
  window?: string;
  service?: string;
  edge?: string;
  errors?: boolean;
  min_ms?: number;
  limit?: number;
}): Promise<{ traces: OTELTraceSummary[] }> =>
  http.get("/otel/trace-summaries", { params }).then((r) => ({
    traces: arr<OTELTraceSummary>(r.data?.traces).map((t) => ({ ...t, services: arr(t.services) })),
  }));

export const getOTELTrace = (traceId: string): Promise<OTELTraceDetail> =>
  http.get(`/otel/traces/${encodeURIComponent(traceId)}`).then((r) => ({
    ...r.data,
    services: arr(r.data?.services),
    spans: arr(r.data?.spans),
    logs: arr(r.data?.logs),
  }));

export const getOTELInsights = (): Promise<{ insights: OTELInsight[] }> =>
  http.get("/otel/insights").then((r) => ({
    insights: arr<OTELInsight>(r.data?.insights).map((i) => ({
      ...i,
      signals: arr(i.signals),
      errors: arr(i.errors),
      trace_ids: arr(i.trace_ids),
      pods: arr(i.pods),
      cause_path: arr(i.cause_path),
      affected: arr(i.affected),
      ai: i.ai ?? { status: "pending" },
    })),
  }));

export const reanalyzeOTELInsight = (id: string): Promise<OTELInsight> =>
  http.post(`/otel/insights/${encodeURIComponent(id)}/analyze`).then((r) => r.data);
