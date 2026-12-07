// Package dashboard serves the KubePilot "Kubernetes Troubleshooting powered by AI" UI and its REST/WebSocket API.
// The Go server embeds the pre-built Next.js static export and exposes all
// backend API endpoints that the dashboard UI consumes.
package dashboard

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"go.uber.org/zap"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/kubepilot/kubepilot/internal/version"
	"github.com/kubepilot/kubepilot/pkg/ai"
	"github.com/kubepilot/kubepilot/pkg/autopilot"
	"github.com/kubepilot/kubepilot/pkg/jobs"
	"github.com/kubepilot/kubepilot/pkg/k8s"
	"github.com/kubepilot/kubepilot/pkg/observability"
	"github.com/kubepilot/kubepilot/pkg/otelautopilot"
	"github.com/kubepilot/kubepilot/pkg/runbooks"
	"github.com/kubepilot/kubepilot/pkg/security"
	"github.com/kubepilot/kubepilot/pkg/telemetry"
)

// Config holds dashboard server configuration.
type Config struct {
	Port                              int
	AIEngine                          *ai.Engine
	Scheduler                         *jobs.Scheduler
	K8sClient                         *k8s.Client
	RCAStore                          *observability.RCAStore
	Watcher                           *observability.ClusterWatcher
	RunbookEngine                     *runbooks.Engine
	Autopilot                         *autopilot.Controller
	OTELAutopilot                     *otelautopilot.Controller
	KubeconfigPath                    string
	Auth                              AuthConfig
	EnableKubeconfigMutationEndpoints bool
	EnableActionMutationEndpoints     bool
	AllowedCORSOrigins                []string
	// Telemetry instruments the HTTP surface and serves /metrics. A nil
	// provider disables both; it is never dereferenced without a guard.
	Telemetry *telemetry.Provider
}

// Server serves the KubePilot dashboard ("Kubernetes Troubleshooting powered by AI") and REST API.
type Server struct {
	mu    sync.RWMutex
	cfg   Config
	guard *security.Guard
	log   *zap.Logger

	k8sClient            *k8s.Client
	activeKubeconfigPath string
	activeContext        string
	knownKubeconfigPaths map[string]struct{}
	stateFilePath        string
	uploadDir            string
	pfManager            *PortForwardManager
	clusters             clusterRegistry
	podUsage             podUsageCache
}

// NewServer creates a dashboard Server.
func NewServer(cfg Config, log *zap.Logger) *Server {
	srv := &Server{
		cfg:                  cfg,
		guard:                security.NewGuard(cfg.K8sClient.Core, log),
		log:                  log,
		k8sClient:            cfg.K8sClient,
		activeKubeconfigPath: cfg.KubeconfigPath,
		knownKubeconfigPaths: map[string]struct{}{},
		pfManager:            NewPortForwardManager(log),
	}

	if cfg.KubeconfigPath != "" {
		srv.knownKubeconfigPaths[cfg.KubeconfigPath] = struct{}{}
	}

	stateFile, uploadDir, err := defaultStatePaths()
	if err == nil {
		srv.stateFilePath = stateFile
		srv.uploadDir = uploadDir
		if st, loadErr := loadKubeconfigState(stateFile); loadErr == nil {
			for _, p := range st.Paths {
				srv.knownKubeconfigPaths[p] = struct{}{}
			}
			if srv.activeKubeconfigPath == "" && st.ActivePath != "" {
				srv.activeKubeconfigPath = st.ActivePath
			}
			if srv.activeContext == "" && st.ActiveContext != "" {
				srv.activeContext = st.ActiveContext
			}
		} else {
			log.Warn("Failed to load persisted kubeconfig state", zap.Error(loadErr))
		}
	} else {
		log.Warn("Failed to initialize kubeconfig state paths", zap.Error(err))
	}

	if srv.activeKubeconfigPath != "" {
		srv.knownKubeconfigPaths[srv.activeKubeconfigPath] = struct{}{}
		srv.persistKubeconfigStateLocked()
	}

	// Collecting pod usage walks every node's kubelet, which takes seconds on
	// a large cluster. Start it now so the first dashboard load is instant.
	srv.warmPodUsage()

	return srv
}

// Handler builds the full HTTP handler: API routes, static dashboard and the
// CORS, auth and telemetry middleware around them.
func (s *Server) Handler() http.Handler {
	router := mux.NewRouter()

	// ── API routes ──────────────────────────────────────────────────────────
	api := router.PathPrefix("/api/v1").Subrouter()

	// Every request may pick its own cluster with the X-KubePilot-Cluster
	// header; see clusters.go.
	api.Use(s.withClusterSelection)

	// Cluster overview
	api.HandleFunc("/clusters", s.handleListClusters).Methods(http.MethodGet)
	api.HandleFunc("/clusters/kubeconfigs", s.handleListKubeconfigs).Methods(http.MethodGet)
	api.HandleFunc("/clusters/contexts", s.handleListContexts).Methods(http.MethodGet)
	if s.cfg.EnableKubeconfigMutationEndpoints {
		api.HandleFunc("/clusters/kubeconfigs", s.handleAddKubeconfig).Methods(http.MethodPost)
		api.HandleFunc("/clusters/kubeconfigs/upload", s.handleUploadKubeconfig).Methods(http.MethodPost)
		api.HandleFunc("/clusters/kubeconfigs/base64", s.handleUploadKubeconfigBase64).Methods(http.MethodPost)
		api.HandleFunc("/clusters/switch", s.handleSwitchCluster).Methods(http.MethodPost)
		api.HandleFunc("/clusters/switch-context", s.handleSwitchContext).Methods(http.MethodPost)
		api.HandleFunc("/clusters/kubeconfigs", s.handleRemoveKubeconfig).Methods(http.MethodDelete)
		api.HandleFunc("/clusters/default", s.handleSetDefaultCluster).Methods(http.MethodPost)
	} else {
		api.HandleFunc("/clusters/kubeconfigs", s.handleMutationDisabled("kubeconfig mutations are disabled")).Methods(http.MethodPost)
		api.HandleFunc("/clusters/kubeconfigs/upload", s.handleMutationDisabled("kubeconfig mutations are disabled")).Methods(http.MethodPost)
		api.HandleFunc("/clusters/kubeconfigs/base64", s.handleMutationDisabled("kubeconfig mutations are disabled")).Methods(http.MethodPost)
		api.HandleFunc("/clusters/switch", s.handleMutationDisabled("kubeconfig mutations are disabled")).Methods(http.MethodPost)
		api.HandleFunc("/clusters/switch-context", s.handleMutationDisabled("kubeconfig mutations are disabled")).Methods(http.MethodPost)
		api.HandleFunc("/clusters/kubeconfigs", s.handleMutationDisabled("kubeconfig mutations are disabled")).Methods(http.MethodDelete)
		api.HandleFunc("/clusters/default", s.handleMutationDisabled("kubeconfig mutations are disabled")).Methods(http.MethodPost)
	}

	api.HandleFunc("/clusters/pods", s.handleListPods).Methods(http.MethodGet)
	api.HandleFunc("/clusters/pods/{namespace}/{pod}/diagnostics", s.handlePodDiagnostics).Methods(http.MethodGet)
	api.HandleFunc("/clusters/deployments", s.handleListDeployments).Methods(http.MethodGet)
	api.HandleFunc("/clusters/nodes", s.handleListNodes).Methods(http.MethodGet)
	api.HandleFunc("/clusters/nodes/{name}/targeting", s.handleNodeTargeting).Methods(http.MethodGet)
	api.HandleFunc("/clusters/crashing-pods", s.handleCrashingPods).Methods(http.MethodGet)
	api.HandleFunc("/clusters/pod-usage", s.handlePodUsage).Methods(http.MethodGet)
	api.HandleFunc("/clusters/residency", s.handleResidency).Methods(http.MethodGet)
	api.HandleFunc("/clusters/service-graph", s.handleServiceGraph).Methods(http.MethodGet)
	api.HandleFunc("/events", s.handleListEvents).Methods(http.MethodGet)
	api.HandleFunc("/troubleshooting/summary", s.handleClusterTroubleshooting).Methods(http.MethodGet)

	// Kubernetes Dashboard browser (read-only resource listing + YAML/logs viewers)
	api.HandleFunc("/namespaces", s.handleListNamespaces).Methods(http.MethodGet)
	api.HandleFunc("/clusters/statefulsets", s.handleListStatefulSets).Methods(http.MethodGet)
	api.HandleFunc("/clusters/daemonsets", s.handleListDaemonSets).Methods(http.MethodGet)
	api.HandleFunc("/clusters/jobs", s.handleListK8sJobs).Methods(http.MethodGet)
	api.HandleFunc("/clusters/cronjobs", s.handleListCronJobs).Methods(http.MethodGet)
	api.HandleFunc("/clusters/ingresses", s.handleListIngresses).Methods(http.MethodGet)
	api.HandleFunc("/clusters/services", s.handleListServices).Methods(http.MethodGet)
	api.HandleFunc("/clusters/configmaps", s.handleListConfigMaps).Methods(http.MethodGet)
	api.HandleFunc("/clusters/secrets", s.handleListSecrets).Methods(http.MethodGet)
	api.HandleFunc("/clusters/pvcs", s.handleListPVCs).Methods(http.MethodGet)
	api.HandleFunc("/clusters/storageclasses", s.handleListStorageClasses).Methods(http.MethodGet)
	api.HandleFunc("/clusters/pods/{namespace}/{pod}/logs", s.handleGetPodLogs).Methods(http.MethodGet)
	api.HandleFunc("/resource/{kind}/{namespace}/{name}/yaml", s.handleGetResourceYAML).Methods(http.MethodGet)
	api.HandleFunc("/config", s.handleGetServerConfig).Methods(http.MethodGet)
	api.HandleFunc("/version", s.handleVersion).Methods(http.MethodGet)

	// Port forwarding. Listing sessions is always read-only; starting/stopping a
	// forward opens a tunnel into the cluster and is gated like other mutations.
	api.HandleFunc("/portforward", s.handleListPortForwards).Methods(http.MethodGet)
	if s.cfg.EnableActionMutationEndpoints {
		api.HandleFunc("/portforward", s.handleStartPortForward).Methods(http.MethodPost)
		api.HandleFunc("/portforward/{id}", s.handleStopPortForward).Methods(http.MethodDelete)
	} else {
		api.HandleFunc("/portforward", s.handleMutationDisabled("port-forward endpoints are disabled")).Methods(http.MethodPost)
		api.HandleFunc("/portforward/{id}", s.handleMutationDisabled("port-forward endpoints are disabled")).Methods(http.MethodDelete)
	}
	// HTTP reverse-proxy to a session's forwarded port. Reachable through the
	// dashboard port (works in containers where the local port isn't published).
	// Only functions for sessions that already exist, so it needs no separate gate.
	api.PathPrefix("/forward/{id}/").HandlerFunc(s.handleForwardProxy)

	// AI
	api.HandleFunc("/ai/health", s.handleAIHealth).Methods(http.MethodGet)
	api.HandleFunc("/ai/interpret", s.handleAIInterpret).Methods(http.MethodPost)
	api.HandleFunc("/ai/troubleshoot/{namespace}/{pod}", s.handleTroubleshoot).Methods(http.MethodGet)
	if s.cfg.EnableActionMutationEndpoints {
		api.HandleFunc("/ai/execute-action", s.handleExecuteSuggestedAction).Methods(http.MethodPost)
	} else {
		api.HandleFunc("/ai/execute-action", s.handleMutationDisabled("action execution endpoints are disabled")).Methods(http.MethodPost)
	}

	// RCA & Anomalies
	api.HandleFunc("/rca", s.handleListRCAReports).Methods(http.MethodGet)
	api.HandleFunc("/rca/{id}", s.handleGetRCAReport).Methods(http.MethodGet)
	api.HandleFunc("/anomalies", s.handleListAnomalies).Methods(http.MethodGet)
	api.HandleFunc("/topology/{namespace}", s.handleTopology).Methods(http.MethodGet)
	api.HandleFunc("/autopilot", s.handleAutopilotStatus).Methods(http.MethodGet)
	// The kill switch (pause) is always available — stopping automation is a
	// safe operation. Resuming re-enables only the startup-configured mode.
	api.HandleFunc("/autopilot/pause", s.handleAutopilotPause).Methods(http.MethodPost)
	api.HandleFunc("/autopilot/resume", s.handleAutopilotResume).Methods(http.MethodPost)
	api.HandleFunc("/watcher", s.handleWatcherStatus).Methods(http.MethodGet)
	api.HandleFunc("/watcher/rca/pause", s.handleWatcherRCAPause).Methods(http.MethodPost)
	api.HandleFunc("/watcher/rca/resume", s.handleWatcherRCAResume).Methods(http.MethodPost)
	// Live mode switch (off | dry-run | active) — applied in-memory, no restart.
	api.HandleFunc("/autopilot/mode", s.handleAutopilotSetMode).Methods(http.MethodPost)

	// OTLP Autopilot — automatic observability engine (separate from remediation Autopilot).
	api.HandleFunc("/otel/autopilot", s.handleOTELAutopilotStatus).Methods(http.MethodGet)
	api.HandleFunc("/otel/autopilot/mode", s.handleOTELAutopilotSetMode).Methods(http.MethodPost)
	api.HandleFunc("/otel/autopilot/pause", s.handleOTELAutopilotPause).Methods(http.MethodPost)
	api.HandleFunc("/otel/autopilot/resume", s.handleOTELAutopilotResume).Methods(http.MethodPost)
	api.HandleFunc("/otel/apps", s.handleOTELApps).Methods(http.MethodGet)
	api.HandleFunc("/otel/metrics", s.handleOTELMetrics).Methods(http.MethodGet)
	api.HandleFunc("/otel/logs", s.handleOTELLogs).Methods(http.MethodGet)
	api.HandleFunc("/otel/traces", s.handleOTELTraces).Methods(http.MethodGet)
	api.HandleFunc("/otel/services/{id}", s.handleOTELService).Methods(http.MethodGet)
	api.HandleFunc("/otel/ingest", s.handleOTELIngest).Methods(http.MethodPost)
	// Standard OTLP/HTTP receiver: point a collector's otlphttp exporter at
	// <dashboard>/api/v1/otel and it appends /v1/{traces,metrics,logs}.
	api.HandleFunc("/otel/v1/traces", s.handleOTLPTraces).Methods(http.MethodPost)
	api.HandleFunc("/otel/v1/metrics", s.handleOTLPMetrics).Methods(http.MethodPost)
	api.HandleFunc("/otel/v1/logs", s.handleOTLPLogs).Methods(http.MethodPost)
	api.HandleFunc("/otel/servicegraph", s.handleOTELServiceGraph).Methods(http.MethodGet)
	api.HandleFunc("/otel/trace-summaries", s.handleOTELTraceSummaries).Methods(http.MethodGet)
	api.HandleFunc("/otel/traces/{traceId}", s.handleOTELTrace).Methods(http.MethodGet)
	api.HandleFunc("/otel/insights", s.handleOTELInsights).Methods(http.MethodGet)
	api.HandleFunc("/otel/insights/{id}/analyze", s.handleOTELInsightAnalyze).Methods(http.MethodPost)

	if s.cfg.EnableActionMutationEndpoints {
		api.HandleFunc("/remediate", s.handleRemediate).Methods(http.MethodPost)
	} else {
		api.HandleFunc("/remediate", s.handleMutationDisabled("action execution endpoints are disabled")).Methods(http.MethodPost)
	}

	// Runbooks
	api.HandleFunc("/runbooks", s.handleListRunbooks).Methods(http.MethodGet)
	if s.cfg.EnableActionMutationEndpoints {
		api.HandleFunc("/runbooks/execute", s.handleExecuteRunbookStep).Methods(http.MethodPost)
	} else {
		api.HandleFunc("/runbooks/execute", s.handleMutationDisabled("action execution endpoints are disabled")).Methods(http.MethodPost)
	}

	// Jobs (Jira-style job management)
	api.HandleFunc("/jobs", s.handleListJobs).Methods(http.MethodGet)
	api.HandleFunc("/jobs", s.handleSubmitJob).Methods(http.MethodPost)
	api.HandleFunc("/jobs/{id}", s.handleGetJob).Methods(http.MethodGet)
	api.HandleFunc("/jobs/{id}/cancel", s.handleCancelJob).Methods(http.MethodPost)

	// Production authorization
	api.HandleFunc("/crcode/authorize", s.handleCRCodeAuthorize).Methods(http.MethodPost)
	api.HandleFunc("/crcode/register", s.handleCRCodeRegister).Methods(http.MethodPost)
	api.HandleFunc("/crcode/revoke", s.handleCRCodeRevoke).Methods(http.MethodPost)

	// Report the matched route template back to the telemetry middleware, so
	// spans and metrics are labelled "/clusters/pods/{namespace}/{pod}" rather
	// than by each concrete pod path.
	if s.cfg.Telemetry != nil {
		router.Use(s.cfg.Telemetry.MuxRouteNamer())
	}

	// Health
	router.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Prometheus scrape endpoint. Registered unconditionally — it answers 404
	// when metrics are disabled — so probing it never depends on how the
	// server was configured.
	if s.cfg.Telemetry != nil {
		router.Handle("/metrics", s.cfg.Telemetry.MetricsHandler()).Methods(http.MethodGet)
	}

	// ── Static Next.js dashboard ─────────────────────────────────────────────
	// In production the dashboard is built to ./dashboard/out and served here.
	// During development, Next.js dev server runs separately on port 3000.
	router.PathPrefix("/").Handler(http.FileServer(http.Dir("./dashboard/out")))

	handler := withCORS(router, s.cfg.AllowedCORSOrigins)
	if s.cfg.Auth.Enabled {
		handler = withAuth(handler, s.cfg.Auth)
	}
	// Telemetry goes outermost so it also sees the requests auth rejects and
	// the CORS preflights — precisely the traffic worth inspecting when the
	// dashboard stops loading for someone.
	if s.cfg.Telemetry != nil {
		handler = s.cfg.Telemetry.HTTPMiddleware(handler)
	}
	return handler
}

// Start begins serving on the configured port until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", s.cfg.Port),
		Handler:      s.Handler(),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 5 * time.Minute, // AI endpoints may take time with local LLMs.
	}

	go func() {
		<-ctx.Done()
		s.pfManager.StopAll()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	s.log.Sugar().Infof("Dashboard listening on http://localhost:%d", s.cfg.Port)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("dashboard server error: %w", err)
	}
	return nil
}

// ─────────────────────────────────────────
// Cluster handlers
// ─────────────────────────────────────────

func (s *Server) handleListPods(w http.ResponseWriter, r *http.Request) {
	k8sClient := s.k8sFor(r)
	ns := r.URL.Query().Get("namespace")
	pods, err := k8sClient.ListPods(r.Context(), ns)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, pods)
}

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	k8sClient := s.k8sFor(r)
	ns := r.URL.Query().Get("namespace")
	deps, err := k8sClient.ListDeployments(r.Context(), ns)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, deps)
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	k8sClient := s.k8sFor(r)
	nodes, err := k8sClient.ListNodes(r.Context())
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, nodes)
}

// handleResidency reports where every pod runs (node, zone, region, country)
// and whether that satisfies its namespace's kubepilot.io/data-residency policy.
func (s *Server) handleResidency(w http.ResponseWriter, r *http.Request) {
	ns := strings.TrimSpace(r.URL.Query().Get("namespace"))
	if strings.EqualFold(ns, "all") {
		ns = ""
	}
	report, err := s.k8sFor(r).GetResidencyReport(r.Context(), ns)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONCompressed(w, r, report)
}

func (s *Server) handleNodeTargeting(w http.ResponseWriter, r *http.Request) {
	k8sClient := s.k8sFor(r)
	name := mux.Vars(r)["name"]
	workloads, err := k8sClient.NodeTargeting(r.Context(), name)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, workloads)
}

func (s *Server) handleCrashingPods(w http.ResponseWriter, r *http.Request) {
	k8sClient := s.k8sFor(r)
	ns := r.URL.Query().Get("namespace")
	pods, err := k8sClient.ListCrashingPods(r.Context(), ns)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, pods)
}

func (s *Server) handleServiceGraph(w http.ResponseWriter, r *http.Request) {
	k8sClient := s.k8sFor(r)
	ns := strings.TrimSpace(r.URL.Query().Get("namespace"))
	// Empty namespace (or "all") means list resources across all namespaces.
	if strings.EqualFold(ns, "all") {
		ns = ""
	}
	graph, err := k8sClient.GetServiceGraph(r.Context(), ns)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, graph)
}

// ─────────────────────────────────────────
// AI handlers
// ─────────────────────────────────────────

func (s *Server) handleAIHealth(w http.ResponseWriter, r *http.Request) {
	status := s.cfg.AIEngine.CheckHealth(r.Context())
	writeJSON(w, status)
}

// handleVersion reports the binary's build provenance (version, build number,
// commit) so the UI and operators can confirm exactly what is deployed.
func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, version.Get())
}

// handleAutopilotStatus returns the autopilot policy, recent self-healing
// decisions, and aggregate counts so the UI can show what KubePilot has been
// doing (or would do, in dry-run mode) automatically.
func (s *Server) handleAutopilotStatus(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Autopilot == nil {
		writeJSON(w, map[string]any{
			"enabled":   false,
			"decisions": []any{},
			"stats":     map[string]int{},
		})
		return
	}

	limit := 50
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}

	s.writeAutopilotStatus(w, s.cfg.Autopilot.Policy(), limit)
}

// handleAutopilotPause engages the global kill switch, immediately halting all
// self-healing. Always available regardless of mutation-endpoint settings.
func (s *Server) handleAutopilotPause(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Autopilot == nil {
		httpError(w, fmt.Errorf("autopilot is not configured"), http.StatusServiceUnavailable)
		return
	}
	policy := s.cfg.Autopilot.Pause()
	s.writeAutopilotStatus(w, policy, 50)
}

// handleAutopilotResume restores the mode that was active before the last pause.
func (s *Server) handleAutopilotResume(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Autopilot == nil {
		httpError(w, fmt.Errorf("autopilot is not configured"), http.StatusServiceUnavailable)
		return
	}
	policy := s.cfg.Autopilot.Resume()
	s.writeAutopilotStatus(w, policy, 50)
}

// handleAutopilotSetMode switches the operating mode at runtime (off | dry-run |
// active) without an env change or restart. The change is applied in-memory; the
// autopilot policy (allowed namespaces, confidence floor, cooldown, rate limit)
// remains the real safety boundary for what active mode may touch.
func (s *Server) handleAutopilotSetMode(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Autopilot == nil {
		httpError(w, fmt.Errorf("autopilot is not configured"), http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}
	mode := autopilot.Mode(strings.ToLower(strings.TrimSpace(body.Mode)))
	switch mode {
	case autopilot.ModeOff, autopilot.ModeDryRun, autopilot.ModeActive:
		// valid
	default:
		httpError(w, fmt.Errorf("invalid mode %q (expected off | dry-run | active)", body.Mode), http.StatusBadRequest)
		return
	}
	policy := s.cfg.Autopilot.SetMode(mode)
	s.writeAutopilotStatus(w, policy, 50)
}

// writeAutopilotStatus renders the standard autopilot status payload.
func (s *Server) writeAutopilotStatus(w http.ResponseWriter, policy autopilot.Policy, limit int) {
	writeJSON(w, map[string]any{
		"enabled":   policy.Mode != autopilot.ModeOff,
		"policy":    policy,
		"decisions": s.cfg.Autopilot.Decisions(limit),
		"stats":     s.cfg.Autopilot.Stats(),
	})
}

// ─────────────────────────────────────────
// Runbook handlers
// ─────────────────────────────────────────

func (s *Server) handleListRunbooks(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.RunbookEngine == nil {
		writeJSON(w, []runbooks.Runbook{})
		return
	}
	writeJSON(w, s.cfg.RunbookEngine.List())
}

func (s *Server) handleExecuteRunbookStep(w http.ResponseWriter, r *http.Request) {
	if s.cfg.RunbookEngine == nil {
		httpError(w, fmt.Errorf("runbook engine not available"), http.StatusServiceUnavailable)
		return
	}
	var req struct {
		RunbookID string            `json:"runbook_id"`
		Step      int               `json:"step"`
		Params    map[string]string `json:"params,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}
	if req.RunbookID == "" {
		httpError(w, fmt.Errorf("runbook_id is required"), http.StatusBadRequest)
		return
	}

	result := s.runbooksFor(r).Execute(r.Context(), req.RunbookID, req.Step, req.Params)
	writeJSON(w, map[string]any{
		"runbook_id": req.RunbookID,
		"step":       req.Step,
		"result":     result,
	})
}

func (s *Server) handleAIInterpret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}
	if req.Command == "" {
		httpError(w, fmt.Errorf("command is required"), http.StatusBadRequest)
		return
	}

	actions, err := s.aiFor(r).Interpret(r.Context(), req.Command)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"actions": actions})
}

func (s *Server) handleTroubleshoot(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	report, err := s.aiFor(r).TroubleshootPod(r.Context(), vars["namespace"], vars["pod"])
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, report)
}

func (s *Server) handleExecuteSuggestedAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action   ai.SuggestedAction `json:"action"`
		ChangeID string             `json:"change_id,omitempty"`
		CRCode   string             `json:"cr_code,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}

	if req.Action.Type == "" {
		httpError(w, fmt.Errorf("action.type is required"), http.StatusBadRequest)
		return
	}

	if req.Action.RequiresCRCode {
		guard := s.guardFor(r)
		if err := guard.Authorize(r.Context(), req.ChangeID, req.CRCode); err != nil {
			httpError(w, err, http.StatusForbidden)
			return
		}
	}

	if req.Action.Command != "" {
		output, err := s.executeSuggestedCommand(r, req.Action.Command)
		if err != nil {
			httpError(w, fmt.Errorf("executing suggested command: %w", err), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{
			"status":  "executed",
			"message": output,
		})
		return
	}

	k8sClient := s.k8sFor(r)
	switch req.Action.Type {
	case ai.ActionRestart:
		if req.Action.Namespace == "" || req.Action.Resource == "" {
			httpError(w, fmt.Errorf("restart action requires namespace and resource"), http.StatusBadRequest)
			return
		}
		if err := k8sClient.RestartDeployment(r.Context(), req.Action.Namespace, req.Action.Resource); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
	case ai.ActionScale:
		if req.Action.Namespace == "" || req.Action.Resource == "" {
			httpError(w, fmt.Errorf("scale action requires namespace and resource"), http.StatusBadRequest)
			return
		}
		if err := k8sClient.ScaleDeployment(r.Context(), req.Action.Namespace, req.Action.Resource, req.Action.Replicas); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
	case ai.ActionDeletePod:
		if req.Action.Namespace == "" || req.Action.Resource == "" {
			httpError(w, fmt.Errorf("delete_pod action requires namespace and resource"), http.StatusBadRequest)
			return
		}
		if err := k8sClient.DeletePod(r.Context(), req.Action.Namespace, req.Action.Resource); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
	case ai.ActionInvestigate, ai.ActionNoOp:
		writeJSON(w, map[string]any{
			"status":  "skipped",
			"message": "Action is informational and does not require execution",
		})
		return
	default:
		httpError(w, fmt.Errorf("unsupported action type %q; provide action.command for command-based fixes", req.Action.Type), http.StatusBadRequest)
		return
	}

	writeJSON(w, map[string]any{
		"status":  "executed",
		"message": "Action executed successfully",
	})
}

// ─────────────────────────────────────────
// Job handlers
// ─────────────────────────────────────────

func (s *Server) handleListJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, s.cfg.Scheduler.ListJobs())
}

func (s *Server) handleSubmitJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		Command   string `json:"command"`
		Schedule  string `json:"schedule,omitempty"`
		TargetEnv string `json:"target_environment"`
		ChangeID  string `json:"change_id,omitempty"`
		CRCode    string `json:"cr_code,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}

	job := &jobs.Job{
		Name:      req.Name,
		Command:   req.Command,
		Schedule:  req.Schedule,
		TargetEnv: req.TargetEnv,
		ChangeID:  req.ChangeID,
		CRCode:    req.CRCode,
	}

	if err := s.cfg.Scheduler.Submit(r.Context(), job); err != nil {
		httpError(w, err, http.StatusForbidden)
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, job)
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	job, ok := s.cfg.Scheduler.GetJob(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, job)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	if err := s.cfg.Scheduler.CancelJob(id); err != nil {
		httpError(w, err, http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ─────────────────────────────────────────
// CR Code handlers
// ─────────────────────────────────────────

func (s *Server) handleCRCodeAuthorize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChangeID string `json:"change_id"`
		CRCode   string `json:"cr_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request: %w", err), http.StatusBadRequest)
		return
	}
	if err := s.guardFor(r).Authorize(r.Context(), req.ChangeID, req.CRCode); err != nil {
		httpError(w, err, http.StatusForbidden)
		return
	}
	writeJSON(w, map[string]string{"status": "authorized"})
}

func (s *Server) handleCRCodeRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChangeID  string     `json:"change_id"`
		CRCode    string     `json:"cr_code"`
		ExpiresAt *time.Time `json:"expires_at,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request: %w", err), http.StatusBadRequest)
		return
	}
	if err := s.guardFor(r).RegisterCRCode(r.Context(), req.ChangeID, req.CRCode, req.ExpiresAt); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, map[string]string{"status": "registered"})
}

func (s *Server) handleCRCodeRevoke(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChangeID string `json:"change_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request: %w", err), http.StatusBadRequest)
		return
	}
	if err := s.guardFor(r).RevokeCRCode(r.Context(), req.ChangeID); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"status": "revoked"})
}

// ─────────────────────────────────────────
// RCA & Anomaly handlers
// ─────────────────────────────────────────

func (s *Server) handleListRCAReports(w http.ResponseWriter, r *http.Request) {
	if s.cfg.RCAStore == nil {
		writeJSON(w, []struct{}{})
		return
	}
	filter := observability.ReportFilter{
		Severity:  r.URL.Query().Get("severity"),
		Namespace: r.URL.Query().Get("namespace"),
		Status:    r.URL.Query().Get("status"),
	}
	if since := r.URL.Query().Get("since"); since != "" {
		if d, err := time.ParseDuration(since); err == nil {
			filter.Since = time.Now().Add(-d)
		}
	}
	reports := s.cfg.RCAStore.ListReports(filter)
	if reports == nil {
		reports = make([]*ai.RCAReport, 0)
	}
	writeJSON(w, reports)
}

func (s *Server) handleGetRCAReport(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	if s.cfg.RCAStore == nil {
		http.NotFound(w, r)
		return
	}
	report := s.cfg.RCAStore.GetReport(id)
	if report == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, report)
}

func (s *Server) handleListAnomalies(w http.ResponseWriter, r *http.Request) {
	if s.cfg.RCAStore == nil {
		writeJSON(w, []struct{}{})
		return
	}
	filter := observability.AnomalyFilter{
		Severity:  r.URL.Query().Get("severity"),
		Namespace: r.URL.Query().Get("namespace"),
	}
	if since := r.URL.Query().Get("since"); since != "" {
		if t, err := time.Parse(time.RFC3339, since); err == nil {
			filter.Since = t
		} else if d, err := time.ParseDuration(since); err == nil {
			filter.Since = time.Now().Add(-d)
		}
	}
	anomalies := s.cfg.RCAStore.ListAnomalies(filter)
	if anomalies == nil {
		anomalies = make([]*observability.Anomaly, 0)
	}
	writeJSON(w, anomalies)
}

func (s *Server) handleTopology(w http.ResponseWriter, r *http.Request) {
	ns := mux.Vars(r)["namespace"]
	correlationEngine := ai.NewCorrelationEngine(s.aiFor(r), s.k8sFor(r), s.log)
	topology, err := correlationEngine.BuildTopology(r.Context(), ns)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, topology)
}

func (s *Server) handleRemediate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ReportID string `json:"report_id"`
		Step     int    `json:"step"`
		CRCode   string `json:"cr_code,omitempty"`
		ChangeID string `json:"change_id,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request: %w", err), http.StatusBadRequest)
		return
	}

	if s.cfg.RCAStore == nil {
		httpError(w, fmt.Errorf("RCA store not available"), http.StatusServiceUnavailable)
		return
	}

	report := s.cfg.RCAStore.GetReport(req.ReportID)
	if report == nil {
		httpError(w, fmt.Errorf("RCA report %q not found", req.ReportID), http.StatusNotFound)
		return
	}

	if req.Step < 0 || req.Step >= len(report.Remediation) {
		httpError(w, fmt.Errorf("step index %d out of range", req.Step), http.StatusBadRequest)
		return
	}

	step := report.Remediation[req.Step]
	// RCA reports come from the background engine, which watches the server's
	// default cluster, so remediation targets that cluster whatever the
	// session has selected.
	k8sClient := s.currentK8sClient()
	guard := s.currentGuard()
	executor := ai.NewRemediationExecutor(k8sClient, guard, ai.RemediationConfig{DryRun: true}, s.log)
	result, err := executor.ExecuteStep(r.Context(), step, req.ChangeID, req.CRCode)
	if err != nil {
		httpError(w, err, http.StatusForbidden)
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleListKubeconfigs(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	active := s.activeKubeconfigPath
	activeCtx := s.activeContext
	paths := make([]string, 0, len(s.knownKubeconfigPaths))
	for p := range s.knownKubeconfigPaths {
		paths = append(paths, p)
	}
	s.mu.RUnlock()
	sort.Strings(paths)

	resp := map[string]any{
		"active_path":    active,
		"active_context": activeCtx,
		"paths":          paths,
	}

	// Include contexts for the active kubeconfig.
	if active != "" {
		if contexts, current, err := k8s.ListContexts(active); err == nil {
			resp["contexts"] = contexts
			if activeCtx == "" {
				resp["active_context"] = current
			}
		}
	}

	writeJSON(w, resp)
}

func (s *Server) handleListContexts(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	active := s.activeKubeconfigPath
	activeCtx := s.activeContext
	s.mu.RUnlock()

	if active == "" {
		writeJSON(w, map[string]any{
			"active_context": "",
			"contexts":       []any{},
		})
		return
	}

	contexts, current, err := k8s.ListContexts(active)
	if err != nil {
		httpError(w, fmt.Errorf("listing contexts: %w", err), http.StatusInternalServerError)
		return
	}
	if activeCtx == "" {
		activeCtx = current
	}
	writeJSON(w, map[string]any{
		"active_context": activeCtx,
		"contexts":       contexts,
	})
}

func (s *Server) handleSwitchContext(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Context string `json:"context"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}
	if req.Context == "" {
		httpError(w, fmt.Errorf("context is required"), http.StatusBadRequest)
		return
	}

	s.mu.RLock()
	kubeconfigPath := s.activeKubeconfigPath
	s.mu.RUnlock()

	if kubeconfigPath == "" {
		httpError(w, fmt.Errorf("no active kubeconfig to switch context on"), http.StatusBadRequest)
		return
	}

	client, err := k8s.NewClientWithContext(kubeconfigPath, req.Context)
	if err != nil {
		httpError(w, fmt.Errorf("connecting with context %q: %w", req.Context, err), http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	s.k8sClient = client
	s.guard = security.NewGuard(client.Core, s.log)
	s.activeContext = req.Context
	if s.cfg.AIEngine != nil {
		s.cfg.AIEngine.SetK8sClient(client)
	}
	if s.cfg.Scheduler != nil {
		s.cfg.Scheduler.SetK8sClient(client)
	}
	s.persistKubeconfigStateLocked()
	s.mu.Unlock()

	s.log.Info("Switched Kubernetes context", zap.String("context", req.Context), zap.String("kubeconfig", kubeconfigPath))
	s.handleListKubeconfigs(w, r)
}

func (s *Server) handleAddKubeconfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path     string `json:"path"`
		Activate *bool  `json:"activate,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}

	path := expandKubeconfigPath(req.Path)
	if path == "" {
		httpError(w, fmt.Errorf("path is required"), http.StatusBadRequest)
		return
	}
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	if _, err := os.Stat(path); err != nil {
		httpError(w, fmt.Errorf("kubeconfig path is not accessible: %w", err), http.StatusBadRequest)
		return
	}

	activate := true
	if req.Activate != nil {
		activate = *req.Activate
	}

	s.finishKubeconfigSave(w, r, path, activate)
}

func (s *Server) handleUploadKubeconfig(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		httpError(w, fmt.Errorf("invalid multipart form: %w", err), http.StatusBadRequest)
		return
	}
	file, header, err := r.FormFile("kubeconfig")
	if err != nil {
		httpError(w, fmt.Errorf("kubeconfig file is required: %w", err), http.StatusBadRequest)
		return
	}
	defer file.Close()

	if s.uploadDir == "" {
		httpError(w, fmt.Errorf("kubeconfig upload directory is not configured"), http.StatusServiceUnavailable)
		return
	}

	baseName := filepath.Base(strings.TrimSpace(header.Filename))
	if baseName == "." || baseName == string(filepath.Separator) || baseName == "" {
		baseName = fmt.Sprintf("uploaded-%d.kubeconfig", time.Now().Unix())
	}
	raw, err := io.ReadAll(file)
	if err != nil {
		httpError(w, fmt.Errorf("reading kubeconfig file: %w", err), http.StatusBadRequest)
		return
	}
	dstPath, err := s.saveKubeconfigBytes(baseName, raw)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}

	s.finishKubeconfigSave(w, r, dstPath, r.FormValue("activate") != "false")
}

func (s *Server) handleUploadKubeconfigBase64(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string `json:"name,omitempty"`
		ContentBase64 string `json:"content_base64"`
		// Activate makes the upload the server's default cluster. It
		// defaults to true for older clients; per-session clients send
		// false and select the new cluster for themselves.
		Activate *bool `json:"activate,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}

	encoded := strings.TrimSpace(req.ContentBase64)
	if encoded == "" {
		httpError(w, fmt.Errorf("content_base64 is required"), http.StatusBadRequest)
		return
	}

	if idx := strings.Index(encoded, ","); strings.HasPrefix(encoded, "data:") && idx > -1 {
		encoded = encoded[idx+1:]
	}
	encoded = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		default:
			return r
		}
	}, encoded)

	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(encoded)
		if err != nil {
			httpError(w, fmt.Errorf("invalid base64 kubeconfig content: %w", err), http.StatusBadRequest)
			return
		}
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = fmt.Sprintf("base64-%d.kubeconfig", time.Now().Unix())
	}
	dstPath, err := s.saveKubeconfigBytes(name, raw)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}

	s.finishKubeconfigSave(w, r, dstPath, req.Activate == nil || *req.Activate)
}

// finishKubeconfigSave registers a saved kubeconfig and, when activate is
// set, makes it the server default. It answers with the cluster list plus the
// IDs of the clusters the file added, so the client can select one.
func (s *Server) finishKubeconfigSave(w http.ResponseWriter, r *http.Request, path string, activate bool) {
	if _, err := clientcmd.LoadFromFile(path); err != nil {
		// Only discard files we wrote; an added path belongs to the operator.
		if s.uploadDir != "" && strings.HasPrefix(path, s.uploadDir+string(filepath.Separator)) {
			_ = os.Remove(path)
		}
		httpError(w, fmt.Errorf("not a valid kubeconfig: %w", err), http.StatusBadRequest)
		return
	}
	if activate {
		if err := s.switchCluster(path); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
	} else {
		s.mu.Lock()
		s.knownKubeconfigPaths[path] = struct{}{}
		s.persistKubeconfigStateLocked()
		s.mu.Unlock()
	}
	s.clusters.forgetPath(path)
	s.writeClustersAdded(w, path)
}

func (s *Server) writeClustersAdded(w http.ResponseWriter, path string) {
	clusters, unavailable, defaultID := s.listClusters()
	added := []string{}
	for _, c := range clusters {
		if c.Kubeconfig == path {
			added = append(added, c.ID)
		}
	}
	s.mu.RLock()
	activePath, activeCtx := s.activeKubeconfigPath, s.activeContext
	paths := make([]string, 0, len(s.knownKubeconfigPaths))
	for p := range s.knownKubeconfigPaths {
		paths = append(paths, p)
	}
	s.mu.RUnlock()
	sort.Strings(paths)
	writeJSON(w, map[string]any{
		// Fields of the older kubeconfig-state response, kept for old clients.
		"active_path":    activePath,
		"active_context": activeCtx,
		"paths":          paths,
		// Cluster-list fields.
		"default_id":  defaultID,
		"clusters":    clusters,
		"unavailable": unavailable,
		"added_path":  path,
		"added_ids":   added,
	})
}

// handleSetDefaultCluster makes a cluster the server default: the one used by
// requests that select none, and the one background Autopilot, RCA and job
// scheduling watch.
func (s *Server) handleSetDefaultCluster(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}
	clusters, _, _ := s.listClusters()
	for _, c := range clusters {
		if c.ID != req.ID {
			continue
		}
		if c.Kubeconfig == "" {
			break
		}
		if err := s.setDefaultCluster(c.Kubeconfig, c.Context); err != nil {
			httpError(w, err, http.StatusBadGateway)
			return
		}
		s.handleListClusters(w, r)
		return
	}
	httpError(w, errUnknownCluster, http.StatusNotFound)
}

func (s *Server) handleSwitchCluster(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, fmt.Errorf("invalid request body: %w", err), http.StatusBadRequest)
		return
	}
	if err := s.switchCluster(req.Path); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	s.handleListKubeconfigs(w, r)
}

func (s *Server) currentK8sClient() *k8s.Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.k8sClient
}

func (s *Server) currentGuard() *security.Guard {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.guard
}

func (s *Server) switchCluster(rawPath string) error {
	return s.setDefaultCluster(rawPath, "")
}

// setDefaultCluster points the server default at a kubeconfig and context
// (empty: the file's current-context).
func (s *Server) setDefaultCluster(rawPath, contextName string) error {
	path := expandKubeconfigPath(rawPath)
	if path == "" {
		return fmt.Errorf("path is required")
	}
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("kubeconfig path is not accessible: %w", err)
	}

	client, err := k8s.NewClientWithContext(path, contextName)
	if err != nil {
		return fmt.Errorf("connecting with kubeconfig %q: %w", path, err)
	}

	s.mu.Lock()
	s.k8sClient = client
	s.guard = security.NewGuard(client.Core, s.log)
	s.activeKubeconfigPath = path
	s.activeContext = contextName // empty: the file's current-context
	s.knownKubeconfigPaths[path] = struct{}{}
	if s.cfg.AIEngine != nil {
		s.cfg.AIEngine.SetK8sClient(client)
	}
	if s.cfg.Scheduler != nil {
		s.cfg.Scheduler.SetK8sClient(client)
	}
	s.persistKubeconfigStateLocked()
	s.mu.Unlock()

	s.log.Info("Switched default Kubernetes cluster", zap.String("kubeconfig", path), zap.String("context", contextName))
	return nil
}

func (s *Server) saveKubeconfigBytes(name string, content []byte) (string, error) {
	if s.uploadDir == "" {
		return "", fmt.Errorf("kubeconfig upload directory is not configured")
	}
	baseName := filepath.Base(strings.TrimSpace(name))
	if baseName == "" || baseName == "." || baseName == string(filepath.Separator) {
		baseName = fmt.Sprintf("uploaded-%d.kubeconfig", time.Now().Unix())
	}
	if !strings.HasSuffix(baseName, ".yaml") && !strings.HasSuffix(baseName, ".yml") && !strings.HasSuffix(baseName, ".kubeconfig") && !strings.HasSuffix(baseName, ".conf") {
		baseName += ".kubeconfig"
	}

	dstPath := filepath.Join(s.uploadDir, baseName)
	if _, err := os.Stat(dstPath); err == nil {
		dstPath = filepath.Join(s.uploadDir, fmt.Sprintf("%d-%s", time.Now().Unix(), baseName))
	}

	if err := os.WriteFile(dstPath, content, 0o600); err != nil {
		return "", fmt.Errorf("saving kubeconfig file: %w", err)
	}
	return dstPath, nil
}

func (s *Server) executeSuggestedCommand(r *http.Request, command string) (string, error) {
	ctx := r.Context()
	command = strings.TrimSpace(command)
	if command == "" {
		return "", fmt.Errorf("command is empty")
	}
	if strings.ContainsAny(command, "\n\r;&|><`") {
		return "", fmt.Errorf("command contains unsupported shell operators")
	}

	parts := strings.Fields(command)
	if len(parts) == 0 {
		return "", fmt.Errorf("command is empty")
	}
	if parts[0] != "kubectl" {
		return "", fmt.Errorf("only kubectl commands are allowed")
	}

	active, activeCtx := s.kubeconfigFor(r)
	if active != "" {
		hasKubeconfig, hasContext := false, false
		for i := 1; i < len(parts); i++ {
			if parts[i] == "--kubeconfig" || strings.HasPrefix(parts[i], "--kubeconfig=") {
				hasKubeconfig = true
			}
			if parts[i] == "--context" || strings.HasPrefix(parts[i], "--context=") {
				hasContext = true
			}
		}
		if !hasKubeconfig {
			prefix := []string{"kubectl", "--kubeconfig", active}
			if activeCtx != "" && !hasContext {
				prefix = append(prefix, "--context", activeCtx)
			}
			parts = append(prefix, parts[1:]...)
		}
	}

	cmd := exec.CommandContext(ctx, parts[0], parts[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		trimmed := strings.TrimSpace(string(out))
		if trimmed == "" {
			trimmed = err.Error()
		}
		return "", errors.New(trimmed)
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		trimmed = "kubectl command executed"
	}
	return trimmed, nil
}

func (s *Server) persistKubeconfigStateLocked() {
	if s.stateFilePath == "" {
		return
	}
	paths := make([]string, 0, len(s.knownKubeconfigPaths))
	for p := range s.knownKubeconfigPaths {
		paths = append(paths, p)
	}
	st := &kubeconfigState{
		ActivePath:    s.activeKubeconfigPath,
		ActiveContext: s.activeContext,
		Paths:         paths,
	}
	if err := saveKubeconfigState(s.stateFilePath, st); err != nil {
		s.log.Warn("Failed to persist kubeconfig state", zap.Error(err))
	}
}

// ─────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// Encoding failure after headers sent — log but cannot change status code.
		_ = err
	}
}

func httpError(w http.ResponseWriter, err error, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func (s *Server) handleMutationDisabled(msg string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		httpError(w, errors.New(msg), http.StatusForbidden)
	}
}

// withCORS adds CORS headers for configured origins.
// If no origins are configured, localhost dashboard origins are allowed by default.
func withCORS(next http.Handler, allowedOrigins []string) http.Handler {
	origins := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		o := strings.TrimSpace(origin)
		if o == "" {
			continue
		}
		origins[o] = struct{}{}
	}
	if len(origins) == 0 {
		origins["http://localhost:8383"] = struct{}{}
		origins["http://127.0.0.1:8383"] = struct{}{}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			// Non-browser or same-origin requests may omit Origin.
			w.Header().Set("Access-Control-Allow-Origin", "")
		} else {
			if _, ok := origins[origin]; ok {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
			}
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, "+ClusterHeader)
		if r.Method == http.MethodOptions {
			if origin != "" {
				if _, ok := origins[origin]; !ok {
					w.WriteHeader(http.StatusForbidden)
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleWatcherStatus reports whether background auto-RCA is enabled.
func (s *Server) handleWatcherStatus(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Watcher == nil {
		httpError(w, fmt.Errorf("watcher is not configured"), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, map[string]any{
		"auto_rca_enabled": s.cfg.Watcher.AutoRCAEnabled(),
	})
}

// handleWatcherRCAPause stops background LLM RCA without stopping the dashboard
// or anomaly detection.
func (s *Server) handleWatcherRCAPause(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Watcher == nil {
		httpError(w, fmt.Errorf("watcher is not configured"), http.StatusServiceUnavailable)
		return
	}
	s.cfg.Watcher.SetAutoRCA(false)
	s.handleWatcherStatus(w, nil)
}

// handleWatcherRCAResume re-enables background LLM RCA.
func (s *Server) handleWatcherRCAResume(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Watcher == nil {
		httpError(w, fmt.Errorf("watcher is not configured"), http.StatusServiceUnavailable)
		return
	}
	s.cfg.Watcher.SetAutoRCA(true)
	s.handleWatcherStatus(w, nil)
}
