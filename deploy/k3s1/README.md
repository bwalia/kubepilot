# KubePilot in k3s1

`values.yaml` is the source of truth for the `kubepilot` release in the home cluster (namespace `kubepilot-system`).
Deploy from the repo with it, never with `--set` or `--reuse-values` alone, or settings drift back to whatever was
typed last.

```bash
export KUBECONFIG=~/.kube/k3s1.yaml   # on the Mac Studio
helm upgrade --install kubepilot charts/kubepilot -n kubepilot-system -f deploy/k3s1/values.yaml
```

> **Before the next `helm upgrade` from this file, read "Current state" below.** The live release has not been
> upgraded since Helm revision 3 (September 2026) and differs from `values.yaml` in ways that matter.

## Image: pinned by digest

`image.digest` in `values.yaml` pins one exact build for both KubePilot and the node agents. It wins over `tag`. A
restart re-pulls the pinned digest, not whatever `:latest` is now, so publishing a new image changes nothing until the
pin moves. To deploy a newer build:

```bash
docker buildx imagetools inspect ghcr.io/bwalia/kubepilot:latest   # note the Digest and the revision label
# put that digest in values.yaml → image.digest, commit, then helm upgrade as above
```

To move the pin without Helm (what was done on 2026-12-07), and to put it back:

```bash
kubectl -n kubepilot-system set image deploy/kubepilot kubepilot=ghcr.io/bwalia/kubepilot@sha256:<digest>
kubectl -n kubepilot-system rollout undo deploy/kubepilot        # back to the previous pin
```

A pin set with `kubectl` is lost at the next `helm upgrade` unless `values.yaml` carries the same digest, so update
both together.

## Ollama

It uses KubePilot's own Ollama on the Mac Studio, `192.168.1.177:11438` (`com.ollama.kubepilot`, installed by
`deploy/macstudio/install-runtime.sh`). Never point it at `:11434`: that Ollama serves OpsAPI on every environment,
and KubePilot's 1–3 minute requests there left OpsAPI's assistant timing out everywhere.

## Dashboard login

**Intended setup (what `values.yaml` asks for):** `kubepilot-dashboard-auth`, a Secret that Helm doesn't manage, so
no password is in git or in the release. Create it once (or again to change the password), then restart the pod:

```bash
kubectl -n kubepilot-system create secret generic kubepilot-dashboard-auth \
  --from-literal=username=admin --from-literal=password="$(openssl rand -base64 24)" \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl -n kubepilot-system rollout restart deploy/kubepilot
```

## Current state (2026-12-07)

The live release was installed before `values.yaml` existed and still runs on settings typed in at the time:

| | Live | `values.yaml` |
|---|---|---|
| Image | `@sha256:03255f77…` (4ac2cd5), set with `kubectl set image` | same digest, via `image.digest` |
| Node agents | `:latest`, which currently resolves to the same build | pinned to the same digest |
| Dashboard login | Secret **`kubepilot-auth`**, created *by Helm* from a username and password stored **inline in the release values** | `existingSecret: kubepilot-dashboard-auth` (does not exist yet) |
| Ollama | `:11438` in the pod args (patched in by hand); the release values still say `:11434` | `:11438` |

So the first `helm upgrade -f values.yaml` must be done in this order. The chart marks the Secret's keys optional, so
without `kubepilot-dashboard-auth` the pod still starts, but `serve` finds no credentials, exits with "dashboard auth
is enabled but no credentials were configured", and crash loops:

1. Create `kubepilot-dashboard-auth` with the command above. Use a **new** password: the inline one has been
   exposed (it is readable by anyone who can run `helm get values`, and was printed in a session on 2026-12-07).
2. Preview with `helm diff upgrade` (or `helm template` against `kubectl get -o yaml`) and read the changes.
3. `helm upgrade` as at the top. Helm then stops managing `kubepilot-auth` and deletes it; the dashboard switches to
   `kubepilot-dashboard-auth`, and the inline password leaves the new release revision. Older revisions still hold
   it, so lower `--history-max` or delete the old `sh.helm.release.v1.kubepilot.v*` Secrets once the upgrade is good.
