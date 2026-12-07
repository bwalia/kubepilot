/**
 * ResidencySection — where the apps physically run, for data-residency review.
 *
 * Four views of the same report:
 *   - By application: a matrix of workloads × countries (pod counts in each
 *     cell), with the zones and regions each app spans.
 *   - By node: every machine with its provider, region, zone and country, and
 *     where that country came from (label / inferred from region / unknown).
 *   - By pod: the full list, filterable, for answering "where exactly is X?".
 *   - By disk: every persistent volume claim and where its data is stored,
 *     which can differ from where the pods using it run.
 *
 * Kubernetes has no country field, so every country is shown with its source.
 * A compliance view must never present a guess as a fact: an unknown country
 * is reported as unknown, not silently omitted.
 */
import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Globe2, MapPin, Server, ShieldAlert, ShieldCheck, ShieldQuestion, Download, Info, HardDrive } from "lucide-react";
import {
  getResidencyReport,
  type ResidencyNode,
  type ResidencyPod,
  type ResidencyReport,
  type ResidencyStatus,
  type ResidencyVolume,
  type ResidencyWorkload,
} from "@/lib/api";
import { qk } from "@/lib/queryKeys";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { SubTabs } from "./SubTabs";
import { ResourceTable, type Column } from "./ResourceTable";

type View = "apps" | "nodes" | "pods" | "disks";

const UNKNOWN = "??";

const regionNames =
  typeof Intl !== "undefined" && "DisplayNames" in Intl
    ? new Intl.DisplayNames(["en"], { type: "region" })
    : null;

export function countryName(code?: string): string {
  if (!code || code === UNKNOWN) return "Unknown";
  try {
    return regionNames?.of(code) ?? code;
  } catch {
    return code;
  }
}

/** 🇬🇧 from "GB" — regional-indicator letters. */
function flag(code?: string): string {
  if (!code || code.length !== 2 || code === UNKNOWN) return "🏳️";
  return String.fromCodePoint(...[...code.toUpperCase()].map((c) => 0x1f1e6 + c.charCodeAt(0) - 65));
}

const STATUS: Record<ResidencyStatus, { label: string; variant: "success" | "danger" | "warning" | "muted"; plain: string }> = {
  compliant: { label: "Compliant", variant: "success", plain: "Runs only in countries its namespace allows." },
  violation: { label: "Outside policy", variant: "danger", plain: "Runs, or stores data, in a country its namespace does not allow." },
  unverified: { label: "Unverified", variant: "warning", plain: "Has a policy, but a node or disk it uses has no known country." },
  no_policy: { label: "No policy", variant: "muted", plain: "Its namespace sets no kubepilot.io/data-residency policy." },
  unscheduled: { label: "Not placed", variant: "muted", plain: "Not on a node yet, or a disk claim not yet bound to a volume." },
};

function StatusBadge({ status }: { status: ResidencyStatus }) {
  const s = STATUS[status];
  return (
    <Badge variant={s.variant} title={s.plain} className="whitespace-nowrap">
      {s.label}
    </Badge>
  );
}

function CountryChip({ code, source }: { code?: string; source?: string }) {
  const known = !!code;
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1.5 whitespace-nowrap text-sm",
        known ? "text-pilot-text-primary" : "text-pilot-warning",
      )}
      title={source === "inferred" ? "Inferred from the cloud region or zone name" : source === "label" ? "Set by a kubepilot.io/country label" : undefined}
    >
      <span aria-hidden="true">{flag(code)}</span>
      <span className="font-semibold">{known ? code : "Unknown"}</span>
      {known && <span className="hidden text-pilot-muted xl:inline">{countryName(code)}</span>}
      {source === "inferred" && <span className="text-xs text-pilot-muted">(inferred)</span>}
    </span>
  );
}

const list = (v: string[] | null | undefined) => (v && v.length ? v.join(", ") : "—");

export function ResidencySection({ namespace }: { namespace: string }) {
  const [view, setView] = useState<View>("apps");
  const { data, isLoading, error } = useQuery({
    queryKey: qk.residency(namespace),
    queryFn: () => getResidencyReport(namespace),
    refetchInterval: 30_000,
  });

  const stats = useMemo(() => summarize(data), [data]);

  return (
    <div className="space-y-6">
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4 2xl:grid-cols-7">
        <Stat icon={Globe2} label="Countries" hint="Where pods run" value={stats.countries} loading={isLoading} />
        <Stat icon={MapPin} label="Regions" hint="topology region" value={stats.regions} loading={isLoading} />
        <Stat icon={MapPin} label="Zones" hint="topology zone" value={stats.zones} loading={isLoading} />
        <Stat
          icon={Server}
          label="Nodes without a country"
          hint="Label them to verify"
          value={stats.unknownNodes}
          tone={stats.unknownNodes > 0 ? "warn" : undefined}
          loading={isLoading}
        />
        <Stat
          icon={HardDrive}
          label="Disks without a country"
          hint="Data location unknown"
          value={stats.unknownDisks}
          tone={stats.unknownDisks > 0 ? "warn" : undefined}
          loading={isLoading}
        />
        <Stat
          icon={ShieldAlert}
          label="Apps outside policy"
          hint="Residency violations"
          value={stats.violations}
          tone={stats.violations > 0 ? "bad" : undefined}
          loading={isLoading}
        />
        <Stat
          icon={ShieldQuestion}
          label="Apps unverified"
          hint="Policy, unknown country"
          value={stats.unverified}
          tone={stats.unverified > 0 ? "warn" : undefined}
          loading={isLoading}
        />
      </div>

      {data && <PolicyBanner report={data} violations={stats.violations} />}

      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 flex-1 [&>div]:mb-0">
          <SubTabs<View>
            label="Residency views"
            tabs={[
              { key: "apps", label: "By application", count: data?.workloads.length },
              { key: "nodes", label: "By node", count: data?.nodes.length },
              { key: "pods", label: "By pod", count: data?.pods.length },
              { key: "disks", label: "By disk", count: data?.volumes?.length },
            ]}
            active={view}
            onChange={setView}
          />
        </div>
        <button
          type="button"
          disabled={!data}
          onClick={() => data && downloadCSV(data, namespace)}
          className="inline-flex h-11 items-center gap-2 rounded-xl border border-pilot-border bg-pilot-surface px-3.5 text-sm font-semibold text-pilot-text-secondary transition-colors hover:text-pilot-text-primary disabled:opacity-50"
        >
          <Download className="h-4 w-4" /> Export CSV
        </button>
      </div>

      {view === "apps" && <AppMatrix report={data} loading={isLoading} error={error} />}
      {view === "nodes" && <NodesTable report={data} loading={isLoading} error={error} />}
      {view === "pods" && <PodsTable report={data} loading={isLoading} error={error} />}
      {view === "disks" && <DisksTable report={data} loading={isLoading} error={error} />}

      <LabellingHelp />
    </div>
  );
}

function summarize(r?: ResidencyReport) {
  const countries = new Set<string>();
  const regions = new Set<string>();
  const zones = new Set<string>();
  for (const p of r?.pods ?? []) {
    if (!p.node) continue;
    countries.add(p.country || UNKNOWN);
    if (p.region) regions.add(p.region);
    if (p.zone) zones.add(p.zone);
  }
  // Data at rest counts too: a disk in a country no pod runs in is still there.
  for (const v of r?.volumes ?? []) {
    if (v.country) countries.add(v.country);
  }
  return {
    countries: [...countries].filter((c) => c !== UNKNOWN).length,
    regions: regions.size,
    zones: zones.size,
    unknownNodes: (r?.nodes ?? []).filter((n) => !n.country).length,
    unknownDisks: (r?.volumes ?? []).filter((v) => v.volume && !v.country).length,
    violations: (r?.workloads ?? []).filter((w) => w.status === "violation").length,
    unverified: (r?.workloads ?? []).filter((w) => w.status === "unverified").length,
  };
}

function PolicyBanner({ report, violations }: { report: ResidencyReport; violations: number }) {
  const policies = Object.entries(report.policies ?? {});
  if (violations > 0) {
    return (
      <div className="flex items-start gap-3 rounded-xl border border-pilot-danger/40 bg-pilot-danger/[0.06] p-4">
        <ShieldAlert className="mt-0.5 h-5 w-5 shrink-0 text-pilot-danger" />
        <div className="text-sm">
          <p className="font-semibold text-pilot-text-primary">
            {violations} {violations === 1 ? "app is" : "apps are"} running or storing data outside the countries their namespace allows.
          </p>
          <p className="mt-1 text-pilot-muted">
            They are listed first under “By application”. Pin them with a nodeSelector or node affinity on{" "}
            <code className="font-mono">kubepilot.io/country</code> or <code className="font-mono">topology.kubernetes.io/region</code>.
          </p>
        </div>
      </div>
    );
  }
  if (policies.length === 0) {
    return (
      <div className="flex items-start gap-3 rounded-xl border border-pilot-border bg-pilot-surface p-4">
        <Info className="mt-0.5 h-5 w-5 shrink-0 text-pilot-accent" />
        <p className="text-sm text-pilot-muted">
          No namespace in this view declares a residency policy, so placement is shown but not checked. Add{" "}
          <code className="font-mono text-pilot-text-secondary">kubepilot.io/data-residency: &quot;GB,IE&quot;</code> as an annotation
          on a namespace to have its pods and disks checked.
        </p>
      </div>
    );
  }
  return (
    <div className="flex items-start gap-3 rounded-xl border border-pilot-success/30 bg-pilot-success/[0.05] p-4">
      <ShieldCheck className="mt-0.5 h-5 w-5 shrink-0 text-pilot-success" />
      <div className="text-sm text-pilot-muted">
        <span className="font-semibold text-pilot-text-primary">No residency violations.</span> Policies:{" "}
        {policies.map(([ns, allowed], i) => (
          <span key={ns}>
            {i > 0 && " · "}
            <span className="font-mono text-pilot-text-secondary">{ns}</span> → {allowed.join(", ")}
          </span>
        ))}
      </div>
    </div>
  );
}

const STATUS_ORDER: Record<ResidencyStatus, number> = {
  violation: 0,
  unverified: 1,
  compliant: 2,
  unscheduled: 3,
  no_policy: 4,
};

/** Workloads × countries, pod counts in each cell. */
function AppMatrix({ report, loading, error }: { report?: ResidencyReport; loading: boolean; error: unknown }) {
  const anyPolicy = Object.keys(report?.policies ?? {}).length > 0;
  const countries = useMemo(() => {
    const set = new Set<string>();
    for (const p of report?.pods ?? []) if (p.node) set.add(p.country || UNKNOWN);
    return [...set].sort((a, b) => (a === UNKNOWN ? 1 : b === UNKNOWN ? -1 : a.localeCompare(b)));
  }, [report]);

  const cells = useMemo(() => {
    const m = new Map<string, number>();
    for (const p of report?.pods ?? []) {
      if (!p.node) continue;
      const key = `${workloadKey(p)}|${p.country || UNKNOWN}`;
      m.set(key, (m.get(key) ?? 0) + 1);
    }
    return m;
  }, [report]);

  const rows = useMemo(
    () =>
      [...(report?.workloads ?? [])].sort(
        (a, b) => STATUS_ORDER[a.status] - STATUS_ORDER[b.status] || a.namespace.localeCompare(b.namespace) || a.name.localeCompare(b.name),
      ),
    [report],
  );

  const columns: Column<ResidencyWorkload>[] = [
    {
      header: "Application",
      cell: (w) => (
        <div className="min-w-0">
          <div className="truncate font-semibold text-pilot-text-primary">{w.name}</div>
          <div className="truncate text-xs text-pilot-muted">
            <span className="font-mono">{w.namespace}</span> · {w.kind} · {w.pods} {w.pods === 1 ? "pod" : "pods"}
          </div>
        </div>
      ),
      sortValue: (w) => `${w.namespace}/${w.name}`,
    },
    ...countries.map<Column<ResidencyWorkload>>((c) => ({
      header: c === UNKNOWN ? "🏳️ Unknown" : `${flag(c)} ${c}`,
      align: "center",
      sortValue: (w) => cells.get(`${w.namespace}|${w.kind}|${w.name}|${c}`) ?? 0,
      cell: (w) => {
        const n = cells.get(`${w.namespace}|${w.kind}|${w.name}|${c}`) ?? 0;
        if (!n) return <span className="text-pilot-border-hover">·</span>;
        const outside = c !== UNKNOWN && w.allowed?.length && !w.allowed.includes(c);
        const unknown = c === UNKNOWN && w.allowed?.length;
        return (
          <span
            className={cn(
              "inline-grid h-7 min-w-[2rem] place-items-center rounded-md px-1.5 text-sm font-bold tabular-nums",
              outside
                ? "bg-pilot-danger/15 text-pilot-danger"
                : unknown
                  ? "bg-pilot-warning/15 text-pilot-warning"
                  : "bg-pilot-accent/12 text-pilot-accent-light",
            )}
            title={`${n} ${n === 1 ? "pod" : "pods"} in ${countryName(c)}`}
          >
            {n}
          </span>
        );
      },
    })),
    {
      header: "Data stored in",
      cell: (w) => <VolumeCountries w={w} />,
      sortValue: (w) => (w.volume_countries ?? []).join(","),
    },
    { header: "Regions", cell: (w) => <span className="text-sm">{list(w.regions)}</span>, hideBelow: "md" },
    { header: "Zones", cell: (w) => <span className="text-sm">{list(w.zones)}</span>, hideBelow: "lg" },
    // An all-dash column on a cluster with no policies is just width.
    ...(anyPolicy
      ? [
          {
            header: "Allowed",
            cell: (w: ResidencyWorkload) => (
              <span className="font-mono text-sm">{w.allowed?.length ? w.allowed.join(", ") : "—"}</span>
            ),
            hideBelow: "md" as const,
          },
        ]
      : []),
    { header: "Residency", cell: (w) => <StatusBadge status={w.status} />, sortValue: (w) => STATUS_ORDER[w.status] },
  ];

  return (
    <ResourceTable
      columns={columns}
      items={rows}
      rowKey={(w) => `${w.namespace}|${w.kind}|${w.name}`}
      loading={loading}
      error={error}
      noun="application"
      searchText={(w) => `${w.namespace} ${w.name} ${w.kind} ${(w.countries ?? []).join(" ")} ${(w.regions ?? []).join(" ")}`}
      searchPlaceholder="Filter by app, namespace, country or region…"
      emptyMessage="No running pods in this scope."
    />
  );
}

/** Where an app's disks are, flagging any outside its namespace's policy. */
function VolumeCountries({ w }: { w: ResidencyWorkload }) {
  if (!w.volumes) return <span className="text-sm text-pilot-muted">No disks</span>;
  const known = w.volume_countries ?? [];
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5 text-sm">
      <HardDrive className="h-3.5 w-3.5 shrink-0 text-pilot-muted" aria-hidden="true" />
      {known.map((c) => {
        const outside = w.allowed?.length && !w.allowed.includes(c);
        return (
          <span
            key={c}
            className={cn("whitespace-nowrap font-semibold", outside ? "text-pilot-danger" : "text-pilot-text-primary")}
            title={countryName(c)}
          >
            {flag(c)} {c}
          </span>
        );
      })}
      {w.unknown_volumes > 0 && (
        <span className="whitespace-nowrap text-pilot-warning" title="Disks whose location could not be worked out">
          {w.unknown_volumes} unknown
        </span>
      )}
    </span>
  );
}

function workloadKey(p: ResidencyPod) {
  return p.owner_kind ? `${p.namespace}|${p.owner_kind}|${p.owner_name}` : `${p.namespace}|Pod|${p.name}`;
}

function NodesTable({ report, loading, error }: { report?: ResidencyReport; loading: boolean; error: unknown }) {
  const columns: Column<ResidencyNode>[] = [
    {
      header: "Node",
      cell: (n) => (
        <div className="flex items-center gap-2">
          <span
            className={cn("h-2 w-2 shrink-0 rounded-full", n.ready ? "bg-pilot-success" : "bg-pilot-danger")}
            title={n.ready ? "Ready" : "Not ready"}
          />
          <span className="font-mono text-sm text-pilot-text-primary">{n.node}</span>
          {n.control_plane && <Badge variant="muted">control plane</Badge>}
        </div>
      ),
      sortValue: (n) => n.node,
    },
    { header: "Country", cell: (n) => <CountryChip code={n.country} source={n.country_source} />, sortValue: (n) => n.country || "zz" },
    { header: "Region", cell: (n) => n.region || "—", sortValue: (n) => n.region || "" },
    { header: "Zone", cell: (n) => n.zone || "—", sortValue: (n) => n.zone || "", hideBelow: "sm" },
    { header: "Provider", cell: (n) => n.provider || "—", hideBelow: "md" },
    { header: "Instance", cell: (n) => <span className="font-mono text-xs">{n.instance_type || "—"}</span>, hideBelow: "lg" },
    { header: "Pods", cell: (n) => <span className="tabular-nums">{n.pod_count}</span>, align: "right", sortValue: (n) => n.pod_count },
  ];
  return (
    <ResourceTable
      columns={columns}
      items={report?.nodes ?? []}
      rowKey={(n) => n.node}
      loading={loading}
      error={error}
      noun="node"
      searchText={(n) => `${n.node} ${n.country ?? ""} ${countryName(n.country)} ${n.region ?? ""} ${n.zone ?? ""} ${n.provider ?? ""}`}
      searchPlaceholder="Filter by node, country, region or zone…"
    />
  );
}

function PodsTable({ report, loading, error }: { report?: ResidencyReport; loading: boolean; error: unknown }) {
  const [status, setStatus] = useState<"" | ResidencyStatus>("");
  const items = useMemo(
    () => (report?.pods ?? []).filter((p) => !status || p.status === status),
    [report, status],
  );
  const columns: Column<ResidencyPod>[] = [
    {
      header: "Pod",
      cell: (p) => (
        <div className="min-w-0">
          <div className="truncate font-mono text-sm text-pilot-text-primary">{p.name}</div>
          <div className="truncate text-xs text-pilot-muted">
            {p.namespace}
            {p.owner_name ? ` · ${p.owner_kind} ${p.owner_name}` : ""}
          </div>
        </div>
      ),
      sortValue: (p) => `${p.namespace}/${p.name}`,
    },
    { header: "Node", cell: (p) => <span className="font-mono text-sm">{p.node || "—"}</span>, sortValue: (p) => p.node || "" },
    { header: "Country", cell: (p) => (p.node ? <CountryChip code={p.country} /> : "—"), sortValue: (p) => p.country || "zz" },
    { header: "Region", cell: (p) => p.region || "—", sortValue: (p) => p.region || "", hideBelow: "sm" },
    { header: "Zone", cell: (p) => p.zone || "—", hideBelow: "md" },
    { header: "Residency", cell: (p) => <StatusBadge status={p.status} />, sortValue: (p) => STATUS_ORDER[p.status] },
  ];
  return (
    <ResourceTable
      columns={columns}
      items={items}
      rowKey={(p) => `${p.namespace}/${p.name}`}
      loading={loading}
      error={error}
      noun="pod"
      searchText={(p) => `${p.namespace} ${p.name} ${p.owner_name ?? ""} ${p.node ?? ""} ${p.country ?? ""} ${p.region ?? ""} ${p.zone ?? ""}`}
      searchPlaceholder="Filter by pod, node, country, region…"
      filterSlot={
        <select
          value={status}
          onChange={(e) => setStatus(e.target.value as "" | ResidencyStatus)}
          aria-label="Residency status"
          className="h-10 rounded-lg border border-pilot-border bg-pilot-surface px-3 text-sm text-pilot-text-primary focus:border-pilot-accent/60 focus:outline-none"
        >
          <option value="">All statuses</option>
          {(Object.keys(STATUS) as ResidencyStatus[]).map((s) => (
            <option key={s} value={s}>
              {STATUS[s].label}
            </option>
          ))}
        </select>
      }
    />
  );
}

function DisksTable({ report, loading, error }: { report?: ResidencyReport; loading: boolean; error: unknown }) {
  const items = useMemo(
    () =>
      [...(report?.volumes ?? [])].sort(
        (a, b) => STATUS_ORDER[a.status] - STATUS_ORDER[b.status] || a.namespace.localeCompare(b.namespace) || a.claim.localeCompare(b.claim),
      ),
    [report],
  );
  const columns: Column<ResidencyVolume>[] = [
    {
      header: "Disk",
      cell: (v) => (
        <div className="min-w-0">
          <div className="truncate font-mono text-sm text-pilot-text-primary">{v.claim}</div>
          <div className="truncate text-xs text-pilot-muted">
            {v.namespace}
            {v.capacity ? ` · ${v.capacity}` : ""}
            {v.storage_class ? ` · ${v.storage_class}` : ""}
          </div>
        </div>
      ),
      sortValue: (v) => `${v.namespace}/${v.claim}`,
    },
    {
      header: "Country",
      cell: (v) => (v.volume ? <CountryChip code={v.country} source={v.country_source} /> : "—"),
      sortValue: (v) => v.country || "zz",
    },
    {
      header: "Location",
      cell: (v) => (
        <div className="min-w-0 text-sm">
          <div className="truncate">
            {v.node ? <span className="font-mono">{v.node}</span> : [v.zone, v.region].filter(Boolean).join(" · ") || "—"}
          </div>
          {(v.node || v.basis) && (
            <div className="truncate text-xs text-pilot-muted">{v.node ? "on this node's own disk" : v.basis}</div>
          )}
        </div>
      ),
      sortValue: (v) => v.node || v.zone || v.region || "",
    },
    { header: "Storage", cell: (v) => <span className="font-mono text-xs">{v.driver || "—"}</span>, hideBelow: "lg" },
    {
      header: "Used by",
      cell: (v) => <span className="text-sm">{v.used_by.length ? v.used_by.join(", ") : <span className="text-pilot-muted">Not mounted</span>}</span>,
      hideBelow: "md",
    },
    { header: "Residency", cell: (v) => <StatusBadge status={v.status} />, sortValue: (v) => STATUS_ORDER[v.status] },
  ];
  return (
    <ResourceTable
      columns={columns}
      items={items}
      rowKey={(v) => `${v.namespace}/${v.claim}`}
      loading={loading}
      error={error}
      noun="disk"
      searchText={(v) =>
        `${v.namespace} ${v.claim} ${v.volume ?? ""} ${v.storage_class ?? ""} ${v.driver ?? ""} ${v.node ?? ""} ${v.country ?? ""} ${v.region ?? ""} ${v.zone ?? ""} ${v.used_by.join(" ")}`
      }
      searchPlaceholder="Filter by claim, app, storage class, country…"
      emptyMessage="No persistent volume claims in this scope."
    />
  );
}

function LabellingHelp() {
  return (
    <details className="rounded-xl border border-pilot-border bg-pilot-surface p-4 text-sm">
      <summary className="cursor-pointer font-semibold text-pilot-text-primary">How location and policy are worked out</summary>
      <div className="mt-3 space-y-3 text-pilot-muted">
        <p>
          <span className="font-semibold text-pilot-text-secondary">Region and zone</span> come from the standard{" "}
          <code className="font-mono">topology.kubernetes.io/region</code> and <code className="font-mono">/zone</code> node labels
          that cloud providers set. On-prem nodes can set <code className="font-mono">kubepilot.io/region</code> and{" "}
          <code className="font-mono">kubepilot.io/zone</code> instead.
        </p>
        <p>
          <span className="font-semibold text-pilot-text-secondary">Country</span> comes from the{" "}
          <code className="font-mono">kubepilot.io/country</code> label (ISO code, e.g. GB) when present; otherwise it is inferred
          from well-known AWS, GCP, Azure, DigitalOcean, Hetzner, Linode and OVH region names and marked “(inferred)”. Anything else
          is reported as Unknown rather than guessed.
        </p>
        <p>
          <span className="font-semibold text-pilot-text-secondary">Disks</span> are placed by, in order: the node they are pinned
          to (local-path, local and hostPath volumes live on one machine); a <code className="font-mono">kubepilot.io/country</code>{" "}
          label on the PersistentVolume; the zone or region in the volume&apos;s topology; or a{" "}
          <code className="font-mono">kubepilot.io/country</code> label or annotation on its StorageClass. Network storage such as
          NFS or Longhorn usually has no topology, so label its StorageClass with where the storage actually is.
        </p>
        <pre className="overflow-x-auto rounded-lg bg-pilot-surface-2 p-3 font-mono text-xs text-pilot-text-secondary">
{`# Say where a node is
kubectl label node <node> kubepilot.io/country=GB kubepilot.io/region=london-dc1

# Say where a storage class keeps its data (e.g. an NFS server in London)
kubectl annotate storageclass <class> kubepilot.io/country=GB

# Restrict a namespace to the UK and Ireland
kubectl annotate namespace <ns> kubepilot.io/data-residency=GB,IE`}
        </pre>
      </div>
    </details>
  );
}

function Stat({
  icon: Icon,
  label,
  hint,
  value,
  tone,
  loading,
}: {
  icon: typeof Globe2;
  label: string;
  hint: string;
  value: number;
  tone?: "warn" | "bad";
  loading?: boolean;
}) {
  return (
    <div
      className={cn(
        "rounded-xl border bg-pilot-surface p-4 shadow-card",
        tone === "bad" && !loading ? "border-pilot-danger/40" : tone === "warn" && !loading ? "border-pilot-warning/40" : "border-pilot-border",
      )}
    >
      {loading ? (
        <div className="h-8 w-10 animate-pulse rounded bg-pilot-surface-2" aria-label="Loading" />
      ) : (
        <div
          className={cn(
            "font-display text-2xl font-bold tabular-nums",
            tone === "bad" ? "text-pilot-danger" : tone === "warn" ? "text-pilot-warning" : "text-pilot-text-primary",
          )}
        >
          {value}
        </div>
      )}
      <div className="mt-1 flex items-start gap-1.5 text-sm font-semibold text-pilot-text-secondary">
        <Icon className="mt-[0.2rem] h-3.5 w-3.5 shrink-0 text-pilot-muted" aria-hidden="true" />
        {label}
      </div>
      <div className="text-xs text-pilot-muted">{hint}</div>
    </div>
  );
}

/** One row per pod and per disk — the format an auditor wants to file. */
function downloadCSV(r: ResidencyReport, namespace: string) {
  const esc = (v: unknown) => {
    const s = v == null ? "" : String(v);
    return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
  };
  const nodeSource = new Map(r.nodes.map((n) => [n.node, n.country_source]));
  const header = ["type", "namespace", "name", "workload_kind", "workload", "node", "zone", "region", "country", "country_name", "country_source", "allowed_countries", "residency_status"];
  const lines = r.pods.map((p) =>
    [
      "pod",
      p.namespace,
      p.name,
      p.owner_kind,
      p.owner_name,
      p.node,
      p.zone,
      p.region,
      p.country,
      p.country ? countryName(p.country) : "",
      p.node ? nodeSource.get(p.node) : "",
      (p.allowed ?? []).join(" "),
      p.status,
    ]
      .map(esc)
      .join(","),
  );
  for (const v of r.volumes ?? []) {
    lines.push(
      [
        "disk",
        v.namespace,
        v.claim,
        "",
        v.used_by.join(" "),
        v.node,
        v.zone,
        v.region,
        v.country,
        v.country ? countryName(v.country) : "",
        v.country_source,
        (v.allowed ?? []).join(" "),
        v.status,
      ]
        .map(esc)
        .join(","),
    );
  }
  const blob = new Blob([[header.join(","), ...lines].join("\n") + "\n"], { type: "text/csv" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = `kubepilot-residency-${namespace || "all"}-${new Date().toISOString().slice(0, 10)}.csv`;
  a.click();
  URL.revokeObjectURL(url);
}
