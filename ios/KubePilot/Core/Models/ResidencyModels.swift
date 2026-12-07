import Foundation

// MARK: - Data residency (GET /api/v1/clusters/residency)
//
// Where every pod runs (node → zone → region → country) and where every
// persistent disk is, checked against each namespace's
// kubepilot.io/data-residency policy. Mirrors pkg/k8s/residency.go.
//
// Go encodes an empty slice as null, so every list here is optional on the wire
// and exposed through a non-optional accessor.

enum ResidencyStatus: String, Codable, Sendable, CaseIterable {
    case compliant
    case violation
    case unverified
    case noPolicy = "no_policy"
    case unscheduled
    /// A status a newer server added that this build does not know.
    case unknown

    init(from decoder: Decoder) throws {
        let raw = try decoder.singleValueContainer().decode(String.self)
        self = ResidencyStatus(rawValue: raw) ?? .unknown
    }

    var label: String {
        switch self {
        case .compliant: "Compliant"
        case .violation: "Outside policy"
        case .unverified: "Unverified"
        case .noPolicy: "No policy"
        case .unscheduled: "Not placed"
        case .unknown: "Unknown"
        }
    }

    var explanation: String {
        switch self {
        case .compliant: "Runs and stores data only in countries its namespace allows."
        case .violation: "Runs, or stores data, in a country its namespace does not allow."
        case .unverified: "Has a policy, but a node or disk it uses has no known country."
        case .noPolicy: "Its namespace sets no kubepilot.io/data-residency policy."
        case .unscheduled: "Not on a node yet, or a disk claim not yet bound to a volume."
        case .unknown: "This server reported a status this app version does not recognise."
        }
    }

    /// Worst first, for sorting lists so problems lead.
    var severityRank: Int {
        switch self {
        case .violation: 0
        case .unverified: 1
        case .unknown: 2
        case .compliant: 3
        case .unscheduled: 4
        case .noPolicy: 5
        }
    }
}

enum CountrySource: String, Codable, Sendable {
    case label, inferred, unknown

    init(from decoder: Decoder) throws {
        let raw = try decoder.singleValueContainer().decode(String.self)
        self = CountrySource(rawValue: raw) ?? .unknown
    }
}

struct ResidencyNode: Codable, Identifiable, Hashable, Sendable {
    var id: String { node }
    let node: String
    let ready: Bool
    let controlPlane: Bool
    let provider: String?
    let region: String?
    let zone: String?
    let country: String?
    let countrySource: CountrySource
    let instanceType: String?
    let podCount: Int

    enum CodingKeys: String, CodingKey {
        case node, ready, provider, region, zone, country
        case controlPlane = "control_plane"
        case countrySource = "country_source"
        case instanceType = "instance_type"
        case podCount = "pod_count"
    }
}

struct ResidencyPod: Codable, Identifiable, Hashable, Sendable {
    var id: String { "\(namespace)/\(name)" }
    let name: String
    let namespace: String
    let ownerKind: String?
    let ownerName: String?
    let phase: String
    let node: String?
    let region: String?
    let zone: String?
    let country: String?
    let allowed: [String]?
    let status: ResidencyStatus

    enum CodingKeys: String, CodingKey {
        case name, namespace, phase, node, region, zone, country, allowed, status
        case ownerKind = "owner_kind"
        case ownerName = "owner_name"
    }

    /// The workload this pod belongs to, matching `ResidencyWorkload.id`.
    var workloadID: String {
        if let ownerKind, !ownerKind.isEmpty, let ownerName {
            return "\(namespace)/\(ownerKind)/\(ownerName)"
        }
        return "\(namespace)/Pod/\(name)"
    }

    var isPlaced: Bool { !(node ?? "").isEmpty }
}

struct ResidencyWorkload: Codable, Identifiable, Hashable, Sendable {
    var id: String { "\(namespace)/\(kind)/\(name)" }
    let namespace: String
    let kind: String
    let name: String
    let pods: Int
    private let nodesRaw: [String]?
    private let zonesRaw: [String]?
    private let regionsRaw: [String]?
    private let countriesRaw: [String]?
    let allowed: [String]?
    private let volumeCountriesRaw: [String]?
    let volumes: Int
    let unknownVolumes: Int
    let status: ResidencyStatus

    var nodes: [String] { nodesRaw ?? [] }
    var zones: [String] { zonesRaw ?? [] }
    var regions: [String] { regionsRaw ?? [] }
    var countries: [String] { countriesRaw ?? [] }
    /// Where the app's disks are; can differ from where its pods run.
    var volumeCountries: [String] { volumeCountriesRaw ?? [] }
    var allowedCountries: [String] { allowed ?? [] }
    var hasPolicy: Bool { !allowedCountries.isEmpty }

    /// True when `country` is outside this app's policy (false with no policy).
    func isOutsidePolicy(_ country: String) -> Bool {
        hasPolicy && !allowedCountries.contains(country)
    }

    enum CodingKeys: String, CodingKey {
        case namespace, kind, name, pods, allowed, volumes, status
        case nodesRaw = "nodes"
        case zonesRaw = "zones"
        case regionsRaw = "regions"
        case countriesRaw = "countries"
        case volumeCountriesRaw = "volume_countries"
        case unknownVolumes = "unknown_volumes"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        namespace = try c.decode(String.self, forKey: .namespace)
        kind = try c.decode(String.self, forKey: .kind)
        name = try c.decode(String.self, forKey: .name)
        pods = try c.decode(Int.self, forKey: .pods)
        nodesRaw = try c.decodeIfPresent([String].self, forKey: .nodesRaw)
        zonesRaw = try c.decodeIfPresent([String].self, forKey: .zonesRaw)
        regionsRaw = try c.decodeIfPresent([String].self, forKey: .regionsRaw)
        countriesRaw = try c.decodeIfPresent([String].self, forKey: .countriesRaw)
        allowed = try c.decodeIfPresent([String].self, forKey: .allowed)
        volumeCountriesRaw = try c.decodeIfPresent([String].self, forKey: .volumeCountriesRaw)
        // Servers from before disk locations existed omit these.
        volumes = try c.decodeIfPresent(Int.self, forKey: .volumes) ?? 0
        unknownVolumes = try c.decodeIfPresent(Int.self, forKey: .unknownVolumes) ?? 0
        status = try c.decode(ResidencyStatus.self, forKey: .status)
    }
}

struct ResidencyVolume: Codable, Identifiable, Hashable, Sendable {
    var id: String { "\(namespace)/\(claim)" }
    let namespace: String
    let claim: String
    let volume: String?
    let storageClass: String?
    let driver: String?
    let capacity: String?
    /// Set when the data lives on one node's own disk (local-path, hostPath).
    let node: String?
    let region: String?
    let zone: String?
    let country: String?
    let countrySource: CountrySource
    /// How the location was worked out, in words.
    let basis: String?
    private let usedByRaw: [String]?
    let allowed: [String]?
    let status: ResidencyStatus

    var usedBy: [String] { usedByRaw ?? [] }
    var isBound: Bool { !(volume ?? "").isEmpty }

    /// "kp-worker-4", or "eu-west-2a · eu-west-2", or nil when nothing is known.
    var locationText: String? {
        if let node, !node.isEmpty { return node }
        let parts = [zone, region].compactMap { $0 }.filter { !$0.isEmpty }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    enum CodingKeys: String, CodingKey {
        case namespace, claim, volume, driver, capacity, node, region, zone, country, basis, allowed, status
        case storageClass = "storage_class"
        case countrySource = "country_source"
        case usedByRaw = "used_by"
    }
}

struct ResidencyReport: Codable, Sendable {
    let nodes: [ResidencyNode]
    let workloads: [ResidencyWorkload]
    let pods: [ResidencyPod]
    let volumes: [ResidencyVolume]
    /// Namespace → allowed country codes, for namespaces that have a policy.
    let policies: [String: [String]]

    enum CodingKeys: String, CodingKey {
        case nodes, workloads, pods, volumes, policies
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        nodes = try c.decodeIfPresent([ResidencyNode].self, forKey: .nodes) ?? []
        workloads = try c.decodeIfPresent([ResidencyWorkload].self, forKey: .workloads) ?? []
        pods = try c.decodeIfPresent([ResidencyPod].self, forKey: .pods) ?? []
        volumes = try c.decodeIfPresent([ResidencyVolume].self, forKey: .volumes) ?? []
        policies = try c.decodeIfPresent([String: [String]].self, forKey: .policies) ?? [:]
    }

    // MARK: Derived

    /// Pods per country for each workload: the cells of the app × country matrix.
    /// Unplaced pods are left out; placed pods with no country count as "".
    var podCountriesByWorkload: [String: [String: Int]] {
        var out: [String: [String: Int]] = [:]
        for pod in pods where pod.isPlaced {
            out[pod.workloadID, default: [:]][pod.country ?? "", default: 0] += 1
        }
        return out
    }

    func pods(of workload: ResidencyWorkload) -> [ResidencyPod] {
        pods.filter { $0.workloadID == workload.id }
    }

    func volumes(of workload: ResidencyWorkload) -> [ResidencyVolume] {
        let label = "\(workload.kind)/\(workload.name)"
        return volumes.filter { $0.namespace == workload.namespace && $0.usedBy.contains(label) }
    }

    /// Known countries that pods or disks are in.
    var countries: [String] {
        var set = Set<String>()
        for pod in pods where pod.isPlaced { if let c = pod.country, !c.isEmpty { set.insert(c) } }
        for v in volumes { if let c = v.country, !c.isEmpty { set.insert(c) } }
        return set.sorted()
    }

    var regions: [String] {
        Set(pods.compactMap(\.region).filter { !$0.isEmpty }).sorted()
    }

    var nodesWithoutCountry: Int { nodes.filter { ($0.country ?? "").isEmpty }.count }
    var disksWithoutCountry: Int { volumes.filter { $0.isBound && ($0.country ?? "").isEmpty }.count }
    var appsOutsidePolicy: Int { workloads.filter { $0.status == .violation }.count }
    var appsUnverified: Int { workloads.filter { $0.status == .unverified }.count }
}

// MARK: - Country display

enum CountryDisplay {
    /// 🇬🇧 for "GB"; a white flag when unknown.
    static func flag(_ code: String?) -> String {
        guard let code, code.count == 2 else { return "🏳️" }
        var scalars = String.UnicodeScalarView()
        for u in code.uppercased().unicodeScalars {
            // Range first: u.value - 65 on anything below "A" would underflow.
            guard (65...90).contains(u.value), let s = Unicode.Scalar(0x1F1E6 + u.value - 65) else { return "🏳️" }
            scalars.append(s)
        }
        return String(scalars)
    }

    /// "United Kingdom" for "GB", "Unknown" when empty.
    static func name(_ code: String?) -> String {
        guard let code, !code.isEmpty else { return "Unknown" }
        return Locale.current.localizedString(forRegionCode: code) ?? code
    }

    /// "🇬🇧 GB", or "🏳️ Unknown".
    static func short(_ code: String?) -> String {
        guard let code, !code.isEmpty else { return "🏳️ Unknown" }
        return "\(flag(code)) \(code)"
    }
}
