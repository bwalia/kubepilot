import Foundation

/// Typed KubePilot REST API surface consumed by the mobile app.
enum KubePilotAPI {
    // MARK: - Health

    static func healthCheck() -> APIRequest {
        APIRequest(path: "../healthz") // handled specially in service layer
    }

    static func version() -> APIRequest {
        APIRequest(path: "version")
    }

    static func serverConfig() -> APIRequest {
        APIRequest(path: "config")
    }

    // MARK: - Clusters

    static func clusters(probe: Bool = false) -> APIRequest {
        APIRequest(path: "clusters", query: probe ? ["probe": "true"] : [:], timeout: 30)
    }

    static func setDefaultCluster(id: String) -> APIRequest {
        let body = try? JSONEncoder.kubePilot.encode(["id": id])
        return APIRequest(path: "clusters/default", method: .post, body: body)
    }

    static func kubeconfigs() -> APIRequest {
        APIRequest(path: "clusters/kubeconfigs")
    }

    /// Saves a kubeconfig on the server. `activate: false` leaves the server
    /// default alone; the app then selects the new cluster for itself.
    static func uploadKubeconfigBase64(name: String, contentBase64: String, activate: Bool = false) -> APIRequest {
        struct Payload: Encodable {
            let name: String
            let content_base64: String
            let activate: Bool
        }
        let body = try? JSONEncoder.kubePilot.encode(Payload(name: name, content_base64: contentBase64, activate: activate))
        return APIRequest(path: "clusters/kubeconfigs/base64", method: .post, body: body)
    }

    // MARK: - Resources

    static func pods(namespace: String = "") -> APIRequest {
        APIRequest(path: "clusters/pods", query: ["namespace": namespace])
    }

    static func crashingPods(namespace: String = "") -> APIRequest {
        APIRequest(path: "clusters/crashing-pods", query: ["namespace": namespace])
    }

    static func deployments(namespace: String = "") -> APIRequest {
        APIRequest(path: "clusters/deployments", query: ["namespace": namespace])
    }

    static func nodes() -> APIRequest {
        APIRequest(path: "clusters/nodes")
    }

    static func namespaces() -> APIRequest {
        APIRequest(path: "namespaces")
    }

    static func events(
        namespace: String = "",
        type: String = "",
        search: String = "",
        limit: Int = 100,
        since: String = "24h"
    ) -> APIRequest {
        APIRequest(
            path: "events",
            query: [
                "namespace": namespace,
                "type": type,
                "search": search,
                "limit": String(limit),
                "since": since,
                "sort": "desc"
            ]
        )
    }

    /// With `top`, only pods in the top N by CPU, memory or storage.
    static func podUsage(namespace: String = "", top: Int? = nil) -> APIRequest {
        var query = ["namespace": namespace]
        if let top { query["top"] = String(top) }
        return APIRequest(path: "clusters/pod-usage", query: query)
    }

    /// Where every pod and disk is (node, zone, region, country) and whether
    /// that satisfies its namespace's data-residency policy.
    static func residency(namespace: String = "") -> APIRequest {
        APIRequest(path: "clusters/residency", query: ["namespace": namespace])
    }

    static func troubleshootingSummary(namespace: String = "") -> APIRequest {
        APIRequest(path: "troubleshooting/summary", query: ["namespace": namespace])
    }

    static func podDiagnostics(namespace: String, pod: String, tailLines: Int = 200) -> APIRequest {
        APIRequest(
            path: "clusters/pods/\(namespace)/\(pod)/diagnostics",
            query: ["tail_lines": String(tailLines)]
        )
    }

    static func podLogs(namespace: String, pod: String, container: String = "", tail: Int = 500) -> APIRequest {
        APIRequest(
            path: "clusters/pods/\(namespace)/\(pod)/logs",
            query: ["container": container, "tail": String(tail)],
            acceptsText: true
        )
    }

    static func resourceYAML(kind: String, namespace: String, name: String) -> APIRequest {
        APIRequest(path: "resource/\(kind)/\(namespace)/\(name)/yaml", acceptsText: true)
    }

    static func services(namespace: String = "") -> APIRequest {
        APIRequest(path: "clusters/services", query: ["namespace": namespace])
    }

    // MARK: - AI & RCA

    static func aiHealth() -> APIRequest {
        APIRequest(path: "ai/health")
    }

    static func troubleshootPod(namespace: String, pod: String) -> APIRequest {
        APIRequest(path: "ai/troubleshoot/\(namespace)/\(pod)", timeout: 180)
    }

    static func interpretCommand(_ command: String) -> APIRequest {
        struct Payload: Encodable { let command: String }
        let body = try? JSONEncoder.kubePilot.encode(Payload(command: command))
        return APIRequest(path: "ai/interpret", method: .post, body: body, timeout: 180)
    }

    static func rcaReports(severity: String = "", namespace: String = "", since: String = "7d") -> APIRequest {
        APIRequest(path: "rca", query: ["severity": severity, "namespace": namespace, "since": since])
    }

    static func rcaReport(id: String) -> APIRequest {
        APIRequest(path: "rca/\(id)")
    }

    static func anomalies(namespace: String = "", since: String = "24h") -> APIRequest {
        APIRequest(path: "anomalies", query: ["namespace": namespace, "since": since])
    }

    static func autopilotStatus(limit: Int = 50) -> APIRequest {
        APIRequest(path: "autopilot", query: ["limit": String(limit)])
    }

    static func autopilotSetMode(_ mode: String) -> APIRequest {
        struct Payload: Encodable { let mode: String }
        let body = try? JSONEncoder.kubePilot.encode(Payload(mode: mode))
        return APIRequest(path: "autopilot/mode", method: .post, body: body)
    }

    static func autopilotPause() -> APIRequest {
        APIRequest(path: "autopilot/pause", method: .post)
    }

    static func autopilotResume() -> APIRequest {
        APIRequest(path: "autopilot/resume", method: .post)
    }

    static func executeAction(_ action: SuggestedAction, changeID: String? = nil, crCode: String? = nil) -> APIRequest {
        struct Payload: Encodable {
            let action: SuggestedAction
            let change_id: String?
            let cr_code: String?
        }
        let payload = Payload(action: action, change_id: changeID, cr_code: crCode)
        let body = try? JSONEncoder.kubePilot.encode(payload)
        return APIRequest(path: "ai/execute-action", method: .post, body: body, timeout: 180)
    }

    static func authorizeCRCode(changeID: String, crCode: String) -> APIRequest {
        struct Payload: Encodable { let change_id: String; let cr_code: String }
        let body = try? JSONEncoder.kubePilot.encode(Payload(change_id: changeID, cr_code: crCode))
        return APIRequest(path: "crcode/authorize", method: .post, body: body)
    }
}

/// High-level service wrapping APIClient with domain methods.
actor KubePilotService {
    static let shared = KubePilotService()
    private let client = APIClient.shared

    private var accountKey: String?

    func configure(account: ServerAccount) async {
        accountKey = account.id
        await client.configure(
            baseURL: account.baseURL,
            authHeader: account.authorizationHeader,
            clusterID: Self.storedCluster(forAccount: account.id)
        )
    }

    // MARK: Cluster selection

    /// The cluster last picked for an account, remembered across launches.
    nonisolated static func storedCluster(forAccount id: String) -> String? {
        UserDefaults.standard.string(forKey: "kubepilot.cluster.\(id)")
    }

    func currentAccountKey() -> String? { accountKey }

    /// Every request that sends cluster data to the AI model checks this, so no
    /// screen, intent or widget can reach the model without the user's consent.
    private func requireAIConsent() throws {
        guard AIConsent.isGranted(account: accountKey) else { throw AIConsentError.notGranted }
    }

    func selectCluster(_ id: String?) async {
        if let accountKey {
            UserDefaults.standard.set(id, forKey: "kubepilot.cluster.\(accountKey)")
        }
        await client.setCluster(id)
    }

    func fetchClusters(probe: Bool = false) async throws -> ClusterListResponse {
        try await client.send(KubePilotAPI.clusters(probe: probe))
    }

    func addKubeconfig(name: String, contents: Data) async throws -> ClusterListResponse {
        try await client.send(KubePilotAPI.uploadKubeconfigBase64(name: name, contentBase64: contents.base64EncodedString()))
    }

    func setDefaultCluster(id: String) async throws -> ClusterListResponse {
        try await client.send(KubePilotAPI.setDefaultCluster(id: id))
    }

    func ping() async throws -> Bool {
        try await client.healthCheck()
    }

    func fetchTroubleshootingSummary(namespace: String = "") async throws -> ClusterTroubleshootingSummary {
        try await client.send(KubePilotAPI.troubleshootingSummary(namespace: namespace))
    }

    func fetchPodUsage(namespace: String = "", top: Int? = nil) async throws -> PodUsageReport {
        try await client.send(KubePilotAPI.podUsage(namespace: namespace, top: top))
    }

    func fetchResidency(namespace: String = "") async throws -> ResidencyReport {
        try await client.send(KubePilotAPI.residency(namespace: namespace))
    }

    func fetchPods(namespace: String = "") async throws -> [PodSummary] {
        try await client.send(KubePilotAPI.pods(namespace: namespace))
    }

    func fetchCrashingPods(namespace: String = "") async throws -> [PodSummary] {
        try await client.send(KubePilotAPI.crashingPods(namespace: namespace))
    }

    func fetchNodes() async throws -> [NodeSummary] {
        try await client.send(KubePilotAPI.nodes())
    }

    func fetchNamespaces() async throws -> [NamespaceSummary] {
        try await client.send(KubePilotAPI.namespaces())
    }

    func fetchEvents(namespace: String = "", type: String = "", limit: Int = 100) async throws -> EventListResponse {
        try await client.send(KubePilotAPI.events(namespace: namespace, type: type, limit: limit))
    }

    func fetchPodDiagnostics(namespace: String, pod: String) async throws -> PodDiagnosticsResponse {
        try await client.send(KubePilotAPI.podDiagnostics(namespace: namespace, pod: pod))
    }

    func fetchPodLogs(namespace: String, pod: String, container: String = "") async throws -> String {
        try await client.sendText(KubePilotAPI.podLogs(namespace: namespace, pod: pod, container: container))
    }

    func fetchResourceYAML(kind: String, namespace: String, name: String) async throws -> String {
        try await client.sendText(KubePilotAPI.resourceYAML(kind: kind, namespace: namespace, name: name))
    }

    func troubleshootPod(namespace: String, pod: String) async throws -> TroubleshootReport {
        try requireAIConsent()
        return try await client.send(KubePilotAPI.troubleshootPod(namespace: namespace, pod: pod))
    }

    func interpretCommand(_ command: String) async throws -> AIInterpretResponse {
        try requireAIConsent()
        return try await client.send(KubePilotAPI.interpretCommand(command))
    }

    func fetchRCAReports() async throws -> [RCAReport] {
        try await client.send(KubePilotAPI.rcaReports())
    }

    func fetchRCAReport(id: String) async throws -> RCAReport {
        try await client.send(KubePilotAPI.rcaReport(id: id))
    }

    func fetchAnomalies() async throws -> [Anomaly] {
        try await client.send(KubePilotAPI.anomalies())
    }

    func fetchKubeconfigState() async throws -> KubeconfigState {
        try await client.send(KubePilotAPI.kubeconfigs())
    }

    func fetchDeployments(namespace: String = "") async throws -> [DeploymentSummary] {
        try await client.send(KubePilotAPI.deployments(namespace: namespace))
    }

    func fetchAIHealth() async throws -> AIHealthResponse {
        try await client.send(KubePilotAPI.aiHealth())
    }

    // MARK: Autopilot

    func fetchAutopilotStatus(limit: Int = 100) async throws -> AutopilotStatus {
        try await client.send(KubePilotAPI.autopilotStatus(limit: limit))
    }

    func setAutopilotMode(_ mode: AutopilotMode) async throws -> AutopilotStatus {
        try await client.send(KubePilotAPI.autopilotSetMode(mode.rawValue))
    }

    func pauseAutopilot() async throws -> AutopilotStatus {
        try await client.send(KubePilotAPI.autopilotPause())
    }

    func resumeAutopilot() async throws -> AutopilotStatus {
        try await client.send(KubePilotAPI.autopilotResume())
    }

    // MARK: Remediation

    func executeAction(_ action: SuggestedAction, changeID: String? = nil, crCode: String? = nil) async throws -> ExecuteActionResult {
        try await client.send(KubePilotAPI.executeAction(action, changeID: changeID, crCode: crCode))
    }

    func authorizeCRCode(changeID: String, crCode: String) async throws {
        try await client.sendVoid(KubePilotAPI.authorizeCRCode(changeID: changeID, crCode: crCode))
    }
}
