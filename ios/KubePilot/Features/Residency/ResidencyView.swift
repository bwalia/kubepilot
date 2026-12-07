import SwiftUI

/// Data residency: which country, region, zone and node every app and disk is
/// in, and whether that is where its namespace allows. The iOS counterpart of
/// the web dashboard's Pilot → Data Residency section.
///
/// Kubernetes has no country field, so a country is shown with its source and
/// an unknown one is shown as Unknown, never guessed.
struct ResidencyView: View {
    @Environment(AppState.self) private var appState
    @State private var report: ResidencyReport?
    @State private var isLoading = false
    @State private var errorMessage: String?
    @State private var tab: ResidencyTab = .apps
    @State private var statusFilter: StatusFilter = .all
    @State private var search = ""

    private var namespace: String { appState.clusterManager.selectedNamespace }

    var body: some View {
        Group {
            if isLoading && report == nil {
                LoadingOverlay(message: "Locating apps and disks…")
            } else if let errorMessage, report == nil {
                ErrorBanner(message: errorMessage) { Task { await load() } }
                    .padding(Theme.spacingMD)
            } else if let report {
                content(report)
            }
        }
        .navigationTitle("Data Residency")
        .navigationBarTitleDisplayMode(.large)
        .themedScreen()
        .searchable(text: $search, prompt: tab.searchPrompt)
        .refreshable { await load() }
        .task(id: namespace) { await load() }
    }

    private func load() async {
        isLoading = true
        errorMessage = nil
        defer { isLoading = false }
        do {
            report = try await KubePilotService.shared.fetchResidency(namespace: namespace)
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    // MARK: Layout

    @ViewBuilder
    private func content(_ report: ResidencyReport) -> some View {
        List {
            Section {
                SummaryGrid(report: report)
                    .listRowInsets(EdgeInsets())
                    .listRowBackground(Color.clear)
                PolicyBanner(report: report)
                    .listRowInsets(EdgeInsets(top: Theme.spacingSM, leading: 0, bottom: 0, trailing: 0))
                    .listRowBackground(Color.clear)
            }

            Section {
                Picker("View", selection: $tab) {
                    ForEach(ResidencyTab.allCases) { tab in
                        Text(tab.title(report)).tag(tab)
                    }
                }
                .pickerStyle(.segmented)
                .listRowInsets(EdgeInsets())
                .listRowBackground(Color.clear)

                if tab != .nodes {
                    FilterChipBar(items: StatusFilter.allCases, selection: $statusFilter) { $0.title }
                        .listRowInsets(EdgeInsets(top: Theme.spacingSM, leading: 0, bottom: 0, trailing: 0))
                        .listRowBackground(Color.clear)
                }
            }

            switch tab {
            case .apps: appsSection(report)
            case .nodes: nodesSection(report)
            case .disks: disksSection(report)
            }

            Section {
                HowItWorks()
            }
            .listRowBackground(Theme.surface)
        }
        .themedList()
        .animation(Theme.Motion.quick, value: tab)
        .animation(Theme.Motion.quick, value: statusFilter)
    }

    @ViewBuilder
    private func appsSection(_ report: ResidencyReport) -> some View {
        let cells = report.podCountriesByWorkload
        let apps = report.workloads
            .filter { statusFilter.matches($0.status) && matches(search, $0.name, $0.namespace, $0.kind, $0.countries.joined(separator: " "), $0.regions.joined(separator: " ")) }
            .sorted { ($0.status.severityRank, $0.namespace, $0.name) < ($1.status.severityRank, $1.namespace, $1.name) }
        Section {
            if apps.isEmpty {
                emptyRow("No applications match.")
            }
            ForEach(apps) { app in
                NavigationLink {
                    ResidencyAppDetailView(app: app, report: report)
                } label: {
                    ResidencyAppRow(app: app, countryCounts: cells[app.id] ?? [:])
                }
                .listRowBackground(Theme.surface)
            }
        } header: {
            Text("\(apps.count) of \(report.workloads.count) applications")
        }
    }

    @ViewBuilder
    private func nodesSection(_ report: ResidencyReport) -> some View {
        let nodes = report.nodes.filter {
            matches(search, $0.node, $0.country ?? "", CountryDisplay.name($0.country), $0.region ?? "", $0.zone ?? "", $0.provider ?? "")
        }
        Section {
            if nodes.isEmpty {
                emptyRow("No nodes match.")
            }
            ForEach(nodes) { node in
                ResidencyNodeRow(node: node)
                    .listRowBackground(Theme.surface)
            }
        } header: {
            Text("\(nodes.count) of \(report.nodes.count) nodes")
        }
    }

    @ViewBuilder
    private func disksSection(_ report: ResidencyReport) -> some View {
        let disks = report.volumes
            .filter { statusFilter.matches($0.status) && matches(search, $0.claim, $0.namespace, $0.storageClass ?? "", $0.driver ?? "", $0.node ?? "", $0.country ?? "", $0.usedBy.joined(separator: " ")) }
            .sorted { ($0.status.severityRank, $0.namespace, $0.claim) < ($1.status.severityRank, $1.namespace, $1.claim) }
        Section {
            if disks.isEmpty {
                emptyRow(report.volumes.isEmpty ? "No persistent volume claims in this scope." : "No disks match.")
            }
            ForEach(disks) { disk in
                ResidencyDiskRow(disk: disk)
                    .listRowBackground(Theme.surface)
            }
        } header: {
            Text("\(disks.count) of \(report.volumes.count) disks")
        }
    }

    private func emptyRow(_ text: String) -> some View {
        Text(text)
            .font(.subheadline)
            .foregroundStyle(Theme.muted)
            .listRowBackground(Theme.surface)
    }

    private func matches(_ query: String, _ fields: String...) -> Bool {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { return true }
        return fields.contains { $0.localizedCaseInsensitiveContains(q) }
    }
}

// MARK: - View state

enum ResidencyTab: String, CaseIterable, Identifiable {
    case apps, nodes, disks
    var id: String { rawValue }

    func title(_ r: ResidencyReport) -> String {
        switch self {
        case .apps: "Apps \(r.workloads.count)"
        case .nodes: "Nodes \(r.nodes.count)"
        case .disks: "Disks \(r.volumes.count)"
        }
    }

    var searchPrompt: String {
        switch self {
        case .apps: "App, namespace, country or region"
        case .nodes: "Node, country, region or zone"
        case .disks: "Claim, app, storage class or country"
        }
    }
}

enum StatusFilter: String, CaseIterable, Hashable {
    case all, violation, unverified, compliant, noPolicy

    var title: String {
        switch self {
        case .all: "All"
        case .violation: "Outside policy"
        case .unverified: "Unverified"
        case .compliant: "Compliant"
        case .noPolicy: "No policy"
        }
    }

    func matches(_ status: ResidencyStatus) -> Bool {
        switch self {
        case .all: true
        case .violation: status == .violation
        case .unverified: status == .unverified
        case .compliant: status == .compliant
        case .noPolicy: status == .noPolicy || status == .unscheduled
        }
    }
}

extension ResidencyStatus {
    var color: Color {
        switch self {
        case .compliant: Theme.success
        case .violation: Theme.danger
        case .unverified: Theme.warning
        case .noPolicy, .unscheduled, .unknown: Theme.muted
        }
    }

    var systemImage: String {
        switch self {
        case .compliant: "checkmark.shield.fill"
        case .violation: "exclamationmark.shield.fill"
        case .unverified: "questionmark.diamond.fill"
        case .noPolicy: "shield.slash"
        case .unscheduled: "clock"
        case .unknown: "questionmark.circle"
        }
    }

    var badge: some View {
        StatusBadge(text: label, color: color, systemImage: systemImage)
            .accessibilityHint(explanation)
    }
}

// MARK: - Summary

private struct SummaryGrid: View {
    let report: ResidencyReport
    private let columns = [GridItem(.flexible()), GridItem(.flexible())]

    var body: some View {
        LazyVGrid(columns: columns, spacing: Theme.spacingSM) {
            MetricCard(
                title: "Countries",
                value: "\(report.countries.count)",
                subtitle: report.countries.isEmpty ? "None known" : report.countries.map { CountryDisplay.short($0) }.joined(separator: "  "),
                tint: Theme.accent
            )
            MetricCard(
                title: "Regions",
                value: "\(report.regions.count)",
                subtitle: report.regions.isEmpty ? "No region labels" : report.regions.joined(separator: ", "),
                tint: Theme.accent
            )
            MetricCard(
                title: "Nodes, no country",
                value: "\(report.nodesWithoutCountry)",
                subtitle: "Label them to verify",
                tint: report.nodesWithoutCountry > 0 ? Theme.warning : Theme.success
            )
            MetricCard(
                title: "Disks, no country",
                value: "\(report.disksWithoutCountry)",
                subtitle: "Data location unknown",
                tint: report.disksWithoutCountry > 0 ? Theme.warning : Theme.success
            )
            MetricCard(
                title: "Outside policy",
                value: "\(report.appsOutsidePolicy)",
                subtitle: "Apps in a disallowed country",
                tint: report.appsOutsidePolicy > 0 ? Theme.danger : Theme.success
            )
            MetricCard(
                title: "Unverified",
                value: "\(report.appsUnverified)",
                subtitle: "Policy, unknown country",
                tint: report.appsUnverified > 0 ? Theme.warning : Theme.success
            )
        }
    }
}

private struct PolicyBanner: View {
    let report: ResidencyReport

    var body: some View {
        SurfaceCard {
            HStack(alignment: .top, spacing: Theme.spacingSM) {
                Image(systemName: icon)
                    .font(.title3)
                    .foregroundStyle(tint)
                VStack(alignment: .leading, spacing: Theme.spacingXS) {
                    Text(title)
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(Theme.textPrimary)
                    Text(detail)
                        .font(.caption)
                        .foregroundStyle(Theme.textSecondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        .overlay(
            RoundedRectangle(cornerRadius: Theme.cornerRadius)
                .strokeBorder(tint.opacity(0.45), lineWidth: 1)
        )
        .accessibilityElement(children: .combine)
    }

    private var violations: Int { report.appsOutsidePolicy }

    private var icon: String {
        if violations > 0 { return "exclamationmark.shield.fill" }
        return report.policies.isEmpty ? "info.circle.fill" : "checkmark.shield.fill"
    }

    private var tint: Color {
        if violations > 0 { return Theme.danger }
        return report.policies.isEmpty ? Theme.accent : Theme.success
    }

    private var title: String {
        if violations > 0 {
            return "\(violations) \(violations == 1 ? "app is" : "apps are") running or storing data outside policy"
        }
        return report.policies.isEmpty ? "Placement shown, not checked" : "No residency violations"
    }

    private var detail: String {
        if violations > 0 {
            return "They are listed first. Pin them with a nodeSelector or node affinity on kubepilot.io/country or topology.kubernetes.io/region."
        }
        if report.policies.isEmpty {
            return "No namespace here declares a policy. Annotate one with kubepilot.io/data-residency=GB (or GB,IE) to have its pods and disks checked."
        }
        return report.policies
            .sorted { $0.key < $1.key }
            .map { "\($0.key) → \($0.value.joined(separator: ", "))" }
            .joined(separator: " · ")
    }
}

// MARK: - Rows

/// One app: its pods per country (the matrix row) and where its disks are.
struct ResidencyAppRow: View {
    let app: ResidencyWorkload
    let countryCounts: [String: Int]

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.spacingXS) {
            HStack(alignment: .firstTextBaseline) {
                Text(app.name)
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(Theme.textPrimary)
                    .lineLimit(1)
                Spacer(minLength: Theme.spacingSM)
                app.status.badge
            }
            Text("\(app.namespace) · \(app.kind) · \(app.pods) \(app.pods == 1 ? "pod" : "pods")")
                .font(Theme.Typography.identifierSmall)
                .foregroundStyle(Theme.muted)
                .lineLimit(1)

            HStack(spacing: Theme.spacingSM) {
                if countryCounts.isEmpty {
                    Label("Not placed", systemImage: "clock")
                        .foregroundStyle(Theme.muted)
                } else {
                    ForEach(countryCounts.sorted { $0.key < $1.key }, id: \.key) { cell in
                        CountryCount(
                            country: cell.key,
                            count: cell.value,
                            outside: !cell.key.isEmpty && app.isOutsidePolicy(cell.key),
                            unknownWithPolicy: cell.key.isEmpty && app.hasPolicy
                        )
                    }
                }
                if app.volumes > 0 {
                    Divider().frame(height: 12)
                    DiskCountries(app: app)
                }
            }
            .font(.caption)
        }
        .padding(.vertical, Theme.spacingXS)
        .accessibilityElement(children: .combine)
    }
}

private struct CountryCount: View {
    let country: String
    let count: Int
    let outside: Bool
    let unknownWithPolicy: Bool

    var body: some View {
        Text("\(CountryDisplay.short(country)) ×\(count)")
            .fontWeight(.semibold)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(tint.opacity(0.16), in: RoundedRectangle(cornerRadius: 6))
            .foregroundStyle(tint)
            .accessibilityLabel("\(count) \(count == 1 ? "pod" : "pods") in \(CountryDisplay.name(country))\(outside ? ", outside policy" : "")")
    }

    private var tint: Color {
        if outside { return Theme.danger }
        if unknownWithPolicy || country.isEmpty { return Theme.warning }
        return Theme.accentLight
    }
}

private struct DiskCountries: View {
    let app: ResidencyWorkload

    var body: some View {
        HStack(spacing: 4) {
            Image(systemName: "externaldrive.fill")
                .foregroundStyle(Theme.muted)
            ForEach(app.volumeCountries, id: \.self) { c in
                Text(CountryDisplay.short(c))
                    .fontWeight(.semibold)
                    .foregroundStyle(app.isOutsidePolicy(c) ? Theme.danger : Theme.textSecondary)
            }
            if app.unknownVolumes > 0 {
                Text("\(app.unknownVolumes) unknown")
                    .foregroundStyle(Theme.warning)
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("Disks: \(app.volumeCountries.map { CountryDisplay.name($0) }.joined(separator: ", "))\(app.unknownVolumes > 0 ? ", \(app.unknownVolumes) of unknown location" : "")")
    }
}

struct ResidencyNodeRow: View {
    let node: ResidencyNode

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.spacingXS) {
            HStack(alignment: .firstTextBaseline) {
                Circle()
                    .fill(node.ready ? Theme.success : Theme.danger)
                    .frame(width: 8, height: 8)
                    .accessibilityLabel(node.ready ? "Ready" : "Not ready")
                Text(node.node)
                    .font(Theme.Typography.identifier)
                    .foregroundStyle(Theme.textPrimary)
                    .lineLimit(1)
                if node.controlPlane {
                    StatusBadge(text: "control plane", color: Theme.purple, systemImage: "crown")
                }
                Spacer(minLength: Theme.spacingSM)
                Text("\(node.podCount) pods")
                    .font(.caption.monospacedDigit())
                    .foregroundStyle(Theme.muted)
            }
            CountryLine(country: node.country, source: node.countrySource)
            Text(locationLine)
                .font(.caption)
                .foregroundStyle(Theme.muted)
                .lineLimit(1)
        }
        .padding(.vertical, Theme.spacingXS)
        .accessibilityElement(children: .combine)
    }

    private var locationLine: String {
        let parts = [node.region, node.zone, node.provider, node.instanceType].compactMap { $0 }.filter { !$0.isEmpty }
        return parts.isEmpty ? "No region or zone labels" : parts.joined(separator: " · ")
    }
}

struct ResidencyDiskRow: View {
    let disk: ResidencyVolume

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.spacingXS) {
            HStack(alignment: .firstTextBaseline) {
                Text(disk.claim)
                    .font(Theme.Typography.identifier)
                    .foregroundStyle(Theme.textPrimary)
                    .lineLimit(1)
                Spacer(minLength: Theme.spacingSM)
                disk.status.badge
            }
            Text([disk.namespace, disk.capacity, disk.storageClass].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · "))
                .font(Theme.Typography.identifierSmall)
                .foregroundStyle(Theme.muted)
                .lineLimit(1)
            if disk.isBound {
                CountryLine(country: disk.country, source: disk.countrySource)
            } else {
                Label("Claim not bound to a volume yet", systemImage: "clock")
                    .font(.caption)
                    .foregroundStyle(Theme.muted)
            }
            if let location = disk.locationText {
                Label(location, systemImage: disk.node == nil ? "mappin.and.ellipse" : "server.rack")
                    .font(.caption)
                    .foregroundStyle(Theme.textSecondary)
            }
            if let basis = disk.basis, !basis.isEmpty {
                Text(disk.node == nil ? basis : "On this node's own disk")
                    .font(.caption2)
                    .foregroundStyle(Theme.muted)
            }
            Text(disk.usedBy.isEmpty ? "Not mounted" : "Used by \(disk.usedBy.joined(separator: ", "))")
                .font(.caption2)
                .foregroundStyle(Theme.muted)
                .lineLimit(2)
        }
        .padding(.vertical, Theme.spacingXS)
        .accessibilityElement(children: .combine)
    }
}

/// "🇬🇧 GB  United Kingdom · inferred", or an amber "Unknown".
private struct CountryLine: View {
    let country: String?
    let source: CountrySource

    var body: some View {
        HStack(spacing: Theme.spacingXS) {
            Text(CountryDisplay.short(country))
                .fontWeight(.semibold)
                .foregroundStyle(known ? Theme.textPrimary : Theme.warning)
            if known {
                Text(CountryDisplay.name(country))
                    .foregroundStyle(Theme.textSecondary)
            }
            if source == .inferred {
                Text("· inferred from region")
                    .foregroundStyle(Theme.muted)
            } else if source == .label {
                Text("· from label")
                    .foregroundStyle(Theme.muted)
            }
        }
        .font(.caption)
        .lineLimit(1)
        .minimumScaleFactor(0.8)
    }

    private var known: Bool { !(country ?? "").isEmpty }
}

// MARK: - App detail

struct ResidencyAppDetailView: View {
    let app: ResidencyWorkload
    let report: ResidencyReport

    var body: some View {
        List {
            Section("Residency") {
                LabeledContent("Status") { app.status.badge }
                Text(app.status.explanation)
                    .font(.caption)
                    .foregroundStyle(Theme.muted)
                LabeledContent("Allowed", value: app.hasPolicy ? app.allowedCountries.joined(separator: ", ") : "No policy")
                LabeledContent("Runs in", value: app.countries.isEmpty ? "—" : app.countries.map { CountryDisplay.short($0) }.joined(separator: ", "))
                LabeledContent("Data stored in", value: dataStoredIn)
                LabeledContent("Regions", value: app.regions.isEmpty ? "—" : app.regions.joined(separator: ", "))
                LabeledContent("Zones", value: app.zones.isEmpty ? "—" : app.zones.joined(separator: ", "))
            }
            .listRowBackground(Theme.surface)

            Section("Pods (\(pods.count))") {
                ForEach(pods) { pod in
                    VStack(alignment: .leading, spacing: 2) {
                        HStack {
                            Text(pod.name)
                                .font(Theme.Typography.identifierSmall)
                                .foregroundStyle(Theme.textPrimary)
                                .lineLimit(1)
                            Spacer(minLength: Theme.spacingSM)
                            pod.status.badge
                        }
                        Text(pod.isPlaced
                             ? "\(pod.node ?? "") · \(pod.zone ?? "no zone") · \(CountryDisplay.short(pod.country))"
                             : "Not on a node (\(pod.phase))")
                            .font(.caption)
                            .foregroundStyle(Theme.muted)
                    }
                    .accessibilityElement(children: .combine)
                }
            }
            .listRowBackground(Theme.surface)

            if !disks.isEmpty {
                Section("Disks (\(disks.count))") {
                    ForEach(disks) { disk in
                        ResidencyDiskRow(disk: disk)
                    }
                }
                .listRowBackground(Theme.surface)
            }
        }
        .themedList()
        .navigationTitle(app.name)
        .navigationBarTitleDisplayMode(.inline)
        .themedScreen()
    }

    private var pods: [ResidencyPod] { report.pods(of: app) }
    private var disks: [ResidencyVolume] { report.volumes(of: app) }

    private var dataStoredIn: String {
        guard app.volumes > 0 else { return "No disks" }
        var parts = app.volumeCountries.map { CountryDisplay.short($0) }
        if app.unknownVolumes > 0 { parts.append("\(app.unknownVolumes) unknown") }
        return parts.joined(separator: ", ")
    }
}

// MARK: - Help

private struct HowItWorks: View {
    var body: some View {
        DisclosureGroup("How location and policy are worked out") {
            VStack(alignment: .leading, spacing: Theme.spacingSM) {
                Text("Region and zone come from the standard topology.kubernetes.io labels cloud providers set; on-prem nodes can set kubepilot.io/region and kubepilot.io/zone.")
                Text("Country comes from a kubepilot.io/country label (e.g. GB). Otherwise it is inferred from well-known cloud region names and marked inferred. Anything else is Unknown, never guessed.")
                Text("Disks follow the node they are pinned to, the volume's own labels or zone, or a kubepilot.io/country label on their storage class — the way to place NFS or Longhorn storage.")
                Text("A namespace's kubepilot.io/data-residency annotation (e.g. GB,IE) lists the countries its pods and disks may be in. This screen reports placement; it does not enforce it.")
            }
            .font(.caption)
            .foregroundStyle(Theme.textSecondary)
            .padding(.top, Theme.spacingXS)
        }
        .font(.subheadline.weight(.semibold))
        .foregroundStyle(Theme.textPrimary)
        .tint(Theme.accentLight)
    }
}
