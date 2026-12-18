# Kubernetes Dashboard

KubePilot ships two complementary experiences served from the same single binary:

| Route        | Title                        | Purpose                                              |
|--------------|------------------------------|------------------------------------------------------|
| `/`          | KubePilot AI Troubleshooting | AI command bar, RCA, anomalies, crashing-pod triage  |
| `/dashboard` | Kubernetes Dashboard         | Lens/Rancher-style read-only cluster resource browser |

A slim global navigation bar (`components/GlobalNav.tsx`) links the two pages and
highlights the active one. The AI Troubleshooting page is unchanged and remains the
default landing page; the Kubernetes Dashboard is purely additive.

The differentiator versus Lens / OpenLens / Rancher: from any pod in the dashboard you
can open the **AI Analysis** tab and run KubePilot's troubleshooting engine for an
instant root-cause analysis — moving directly from cluster visibility into AI-assisted
diagnosis.

## Architecture

```
┌──────────────────────────────┐     /api/v1/*      ┌────────────────────────────┐
│ Next.js static export (SPA)  │ ─────────────────▶ │ Go dashboard server        │
│  pages/dashboard/index.tsx   │                    │  internal/dashboard/       │
│  components/dashboard/*       │ ◀───────────────── │   k8s_browser.go (handlers)│
└──────────────────────────────┘     JSON / text    │   server.go (routing)      │
                                                     └────────────┬───────────────┘
                                                                  │ client-go
                                                     ┌────────────▼───────────────┐
                                                     │ pkg/k8s/*  (typed wrappers) │
                                                     └────────────┬───────────────┘
                                                                  │
                                                     ┌────────────▼───────────────┐
                                                     │ Kubernetes API server       │
                                                     └─────────────────────────────┘
```

### Static-export constraint

`dashboard/next.config.js` uses `output: "export"`, so there is no Node.js runtime in
production — the Go binary serves pre-built static files from `dashboard/out`. This means
**no server-side dynamic routes**. The dashboard therefore uses a single
`pages/dashboard/index.tsx` page that keeps all navigation in React state
(selected namespace, active section, selected pod). The pod detail view is a client-side
slide-over **drawer**, not a `[param]` file route.

### Frontend layout

- `pages/dashboard/index.tsx` — page shell: namespace selector + section tabs (Workloads,
  Network, Config & Storage, Cluster Health, Events), plus the pod-detail and YAML drawers.
- `components/dashboard/WorkloadsSection.tsx` — Pods / Deployments / StatefulSets /
  DaemonSets / Jobs / CronJobs. Pods reuse `components/PodTable.tsx`.
- `components/dashboard/NetworkSection.tsx` — Services, Ingresses.
- `components/dashboard/ConfigSection.tsx` — ConfigMaps, Secrets, PVCs, StorageClasses.
- `components/dashboard/ClusterHealthSection.tsx` — reuses `ClusterResourceCharts` plus the
  `/troubleshooting/summary` insights, problem pods, and node health.
- `components/dashboard/EventsSection.tsx` — reuses `ClusterEventsTroubleshooting`.
- `components/dashboard/PodDetailDrawer.tsx` — tabs: Overview, Containers, Logs, Events,
  YAML, AI Analysis.
- `components/ui/*` — shadcn/ui primitives (Dialog/Drawer, Tabs, Tooltip, Badge, Button,
  Separator) themed to the existing `pilot-*` palette.

### UI stack note

shadcn/ui components are plain React source files owned in this repo (`components/ui/`),
wrapping Radix primitives and styled with Tailwind + `class-variance-authority`. They
coexist with the existing hand-rolled `pilot-*` components; shadcn's own CSS variables are
not introduced, so there is no token collision — all dashboard components use `pilot-*`
classes directly.

## API flow

All endpoints are under `/api/v1` and are **read-only GETs** (no new mutation endpoints).

| Endpoint                                          | Backend method                  |
|---------------------------------------------------|----------------------------------|
| `GET /namespaces`                                 | `ListNamespaces`                 |
| `GET /clusters/statefulsets?namespace=`           | `ListStatefulSets`               |
| `GET /clusters/daemonsets?namespace=`             | `ListDaemonSets`                 |
| `GET /clusters/jobs?namespace=`                   | `ListJobs`                       |
| `GET /clusters/cronjobs?namespace=`               | `ListCronJobs`                   |
| `GET /clusters/ingresses?namespace=`              | `ListIngresses`                  |
| `GET /clusters/services?namespace=`               | `ListServices`                   |
| `GET /clusters/configmaps?namespace=`             | `ListConfigMaps`                 |
| `GET /clusters/secrets?namespace=`                | `ListSecrets` (metadata only)    |
| `GET /clusters/pvcs?namespace=`                   | `ListPVCs`                       |
| `GET /clusters/storageclasses`                    | `ListStorageClasses`             |
| `GET /clusters/pods/{ns}/{pod}/logs?container=&tail=` | `GetPodLogs`                 |
| `GET /resource/{kind}/{namespace}/{name}/yaml`    | `GetResourceYAML` (sanitized)    |
| `GET /config`                                     | server capability flags          |

Reused existing endpoints: `/clusters/pods`, `/clusters/deployments`,
`/clusters/pods/{ns}/{pod}/diagnostics`, `/events`, `/troubleshooting/summary`,
`/ai/troubleshoot/{ns}/{pod}`.

## Security model

### Sign-in

With `dashboard_auth_enabled`, every route but `/healthz` (and `/metrics`, unless
`metrics_require_auth`) needs one of: a Bearer token, Basic credentials, or a
**"Login with OpsAPI"** session.

"Login with OpsAPI" replaces the browser's Basic-auth prompt with a sign-in page that sends
people to [OpsAPI](https://opsapi.org)'s hosted sign-in (email + password, emailed code,
Google, or an existing OpsAPI session), so the dashboard uses the same accounts as the
OpsAPI admin UI:

| Setting (env `KUBEPILOT_…`) | |
| --- | --- |
| `DASHBOARD_AUTH_OPSAPI_URL` | OpsAPI, e.g. `https://opsapi.workstation.co.uk`. Setting it turns the feature on. |
| `DASHBOARD_AUTH_PUBLIC_URL` | This dashboard's origin as browsers see it. OpsAPI only hands tokens to origins it trusts: add it to OpsAPI's `PASSWORD_RESET_ALLOWED_ORIGINS` (or its CORS allow-list). |
| `DASHBOARD_AUTH_ALLOWED_EMAILS` | Specific people: comma-separated OpsAPI account emails. |
| `DASHBOARD_AUTH_ALLOWED_NAMESPACES` | A group: active members of these OpsAPI namespaces (slugs). Manage who is in it from the OpsAPI admin UI, e.g. a `kubepilot-admins` namespace. |
| `DASHBOARD_AUTH_ALLOWED_ROLES` | OpsAPI global roles, e.g. `administrative`. |
| `DASHBOARD_AUTH_SESSION_SECRET` | Signs the session cookie. Unset = random per process, so a restart signs everyone out. |
| `DASHBOARD_AUTH_SESSION_TTL` | Default `12h`. |

Someone may sign in if **any** of the three allowlists matches; at least one must be set,
because OpsAPI accounts can be self-registered (startup refuses otherwise). The session
remembers which entry let the person in, so removing that email, namespace or role from
the config ends it at the next restart. Removing someone from a namespace or role *in
OpsAPI* takes effect at their next sign-in — at most `DASHBOARD_AUTH_SESSION_TTL` later.

The flow: `/auth/login` → `/auth/start` (sets a single-use state cookie) → OpsAPI
`/auth/signin` → `/auth/callback?token=…`. The callback checks the state, asks OpsAPI
`GET /auth/me` whose token it is (so KubePilot needs no OpsAPI signing key), requires an
active account that matches an allowlist, and sets its own `HttpOnly`, `SameSite=Lax` session
cookie (`Secure` on an https public URL). The OpsAPI token is not kept. `/auth/logout`
also signs out of OpsAPI. Unauthenticated page loads redirect to the sign-in page; API
calls get `401` with `X-KubePilot-Login: /auth/login` and no `WWW-Authenticate`, so no
browser prompt. Bearer and Basic credentials keep working for API clients such as the
iOS app. Helm: `kubepilot.auth.opsapi.{url,publicURL,allowedEmails,allowedNamespaces,allowedRoles}` plus a
`sessionSecret` key in the auth Secret.

### Secret redaction (two layers)

1. **List layer** — `pkg/k8s/config_secrets.go` `ListSecrets` returns a `SecretSummary`
   with only name, namespace, type, and key count. It never reads `.Data`/`.StringData`,
   and the struct has no field that could carry a value.
2. **YAML layer** — `pkg/k8s/yaml_view.go` `GetResourceYAML` strips the `data` and
   `stringData` blocks for `kind == Secret`, and removes `metadata.managedFields` for every
   resource. Covered by `TestGetResourceYAML_RedactsSecretData` and
   `TestListSecrets_NeverExposesData`.

ServiceAccount tokens and private keys live inside Secrets and are therefore never exposed.

### Mutation gating

The dashboard is read-only by default. The `GET /api/v1/config` endpoint reports
`mutations_enabled` from the server's `EnableActionMutationEndpoints` flag. The AI Analysis
tab's action buttons are disabled (with a tooltip) unless mutations are enabled; when
enabled, actions that require a change-record code route through the existing
`CRCodeApproval` modal and the gated `/ai/execute-action` endpoint.

### RBAC

The service account KubePilot runs as needs read access to the browsed resources:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: kubepilot-dashboard-reader
rules:
  - apiGroups: [""]
    resources: [namespaces, pods, pods/log, services, configmaps, secrets,
                persistentvolumeclaims, nodes, events]
    verbs: [get, list, watch]
  - apiGroups: ["apps"]
    resources: [deployments, statefulsets, daemonsets, replicasets]
    verbs: [get, list, watch]
  - apiGroups: ["batch"]
    resources: [jobs, cronjobs]
    verbs: [get, list, watch]
  - apiGroups: ["networking.k8s.io"]
    resources: [ingresses]
    verbs: [get, list, watch]
  - apiGroups: ["storage.k8s.io"]
    resources: [storageclasses]
    verbs: [get, list, watch]
```

`secrets` is included so secret *metadata* and redacted YAML can be listed. Restrict or
remove it if even metadata visibility is undesirable; the dashboard degrades gracefully
(the Secrets tab simply shows an error).

The dashboard never bypasses Kubernetes RBAC — every call uses the same client credentials
as the rest of KubePilot.

## Data residency

**Pilot → Data Residency** (also in the command palette, and linked from
*Cluster Health → Machines*) shows where every pod physically runs, as a
matrix of applications × countries (with where each app's disks are) plus
per-node, per-pod and per-disk tables, with a
CSV export for audits. Backed by `GET /api/v1/clusters/residency?namespace=`.

| Fact | Where it comes from |
| --- | --- |
| Region / zone | `topology.kubernetes.io/region` / `zone` (legacy `failure-domain.beta.*` too); on-prem nodes can set `kubepilot.io/region` / `kubepilot.io/zone` |
| Country | `kubepilot.io/country` node label (ISO 3166-1 alpha-2) if set; otherwise inferred from well-known AWS / GCP / Azure / DigitalOcean / Hetzner / Linode / OVH region names and marked *inferred*; otherwise **Unknown** — never guessed |
| Disk location | Per PersistentVolumeClaim, in order: the node a local-path / local / hostPath volume is pinned to; `kubepilot.io/country` on the PV; zone/region from the PV's node affinity or topology labels (incl. EBS, GKE PD and Azure Disk CSI keys); `kubepilot.io/country` label or annotation on the StorageClass (use this for NFS, Longhorn and other network storage) |
| Policy | `kubepilot.io/data-residency` on the namespace — an annotation (`GB,IE`) or a label (`GB.IE`, since labels can't hold commas) |

Each pod and each disk is `compliant`, `violation` (running in a country the namespace does
not allow), `unverified` (policy set, but the node's country is unknown),
`no_policy` or `unscheduled`. An application takes the worst status of its pods and the disks they mount,
so an app whose pods run in GB but whose volume is in Ireland is flagged.

```bash
kubectl label node <node> kubepilot.io/country=GB kubepilot.io/region=london-dc1
kubectl annotate namespace <ns> kubepilot.io/data-residency=GB,IE
kubectl annotate storageclass <class> kubepilot.io/country=GB
```

The page reports placement; it does not enforce it. To keep pods in a country,
add a nodeSelector or node affinity on `kubepilot.io/country` (or the region
label) to the workload.

## Port forwarding

The dashboard can start `kubectl`-style port-forwards against the target cluster for Pods and
Services (auto-resolving service → backing pod and named target ports). Endpoints live under
`/api/v1/portforward` and are gated by `EnableActionMutationEndpoints` (list is read-only/always
on; start/stop are gated).

Because KubePilot often runs in a container where the auto-assigned local port is **not** published
to the host, each session also exposes an HTTP reverse-proxy path through the already-published
dashboard port:

```
GET /api/v1/forward/{session_id}/...  →  127.0.0.1:{local_port}  →  pod
```

The UI surfaces this as the primary **Access URL** (e.g.
`http://localhost:8383/api/v1/forward/<id>/`). It is **HTTP-only** — raw TCP protocols (databases,
DNS) can't be tunnelled through a browser; for those, use the direct `localhost:<local_port>`
address from a host that can reach the server (i.e. run KubePilot natively or publish the port).

## Performance

Resource lists and logs use TanStack Query polling (15s interval, inherited from
`_app.tsx`). The pod-detail Logs tab polls the same way and offers manual refresh and a
configurable tail size (200/500/1000). WebSocket / watch-based streaming is a planned
follow-up and is intentionally out of scope for this version.

## Screenshots

- `[Screenshot: Workloads section — pods table with a crashing pod]`
- `[Screenshot: Pod detail drawer — AI Analysis tab with root cause]`
- `[Screenshot: Config & Storage — Secrets tab showing the redaction banner]`
- `[Screenshot: Cluster Health — resource gauges, insights, node health]`

## Build & deploy

```bash
# Build the static dashboard (emits dashboard/out)
make dashboard

# Build the Go binary (embeds/serves dashboard/out)
make build

# Run locally — dashboard on :8383, MCP on :9090
./dist/kubepilot serve

# Open the two experiences
open http://localhost:8383/            # AI Troubleshooting
open http://localhost:8383/dashboard/  # Kubernetes Dashboard
```

### Development workflow

```bash
# Terminal 1 — Go API server on :8383
make run-server

# Terminal 2 — Next.js dev server on :3000 (proxies /api/* to :8383)
make dashboard-dev
```

To enable write actions (scale/restart/execute) in the dashboard, start the server with
action mutations enabled (`enable_action_mutations: true` in config or
`KUBEPILOT_ENABLE_ACTION_MUTATIONS=true`). Actions still require change-record code
authorization where flagged.
