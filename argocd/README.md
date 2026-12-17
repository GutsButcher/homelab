# Argo CD (self-managed)

Argo CD runs from this folder. The root ApplicationSet (`applicationsets/root.yaml`) turns
`argocd/` into an Application named `argocd`, and that Application owns the ApplicationSet.
After the one-time bootstrap, every change to Argo CD itself goes through git.

```
argocd/
├── kustomization.yaml     # entry point: the `argocd` Application renders this
├── install/               # upstream install.yaml, pinned by commit + image digest
├── configmaps/            # patches merged over upstream ConfigMaps: only our keys
├── projects/              # AppProjects
└── applicationsets/       # root ApplicationSet: one Application per folder
```

## How apps get created

The root ApplicationSet generates one Application per folder:

| Folder              | Application          | Namespace  | RollingSync step |
| ------------------- | -------------------- | ---------- | ---------------- |
| `argocd/`           | `argocd`             | `argocd`   | 1                |
| `CRDs/<x>/`         | `crds-<x>`           | `<x>`      | 2                |
| `infrastructure/<x>/` | `infrastructure-<x>` | `<x>`    | 3                |
| `applications/<x>/` | `applications-<x>`   | `<x>`      | 4                |

- A folder whose name starts with `_` is staged: it's in git but gets no Application.
  Rename `_foo` → `foo` to deploy it.
- Each step waits for the previous one to be Healthy. Deletion runs in reverse.
- RollingSync needs `applicationsetcontroller.enable.progressive.syncs: "true"`
  (`configmaps/argocd-cmd-params-cm.yaml`). Without it the strategy is ignored, and since
  the template has no `automated:` block, **nothing syncs**.
- A new top-level layer needs its own `rollingSync` step. An Application that matches no
  step is never synced.

## Bootstrap (once per cluster)

The generator reads the repo's default branch (`HEAD` = `main`), so merge first.

```bash
kubectl apply -k argocd --server-side --force-conflicts
```

This adopts the running Argo CD, adds the `homelab` AppProject and the root ApplicationSet.
From here on, don't `kubectl apply` in this folder: commit instead.

## Change config

Add the key to the matching file in `configmaps/`, or add a new patch file there and list
it under `patches:` in `kustomization.yaml`. Upstream defaults in the same ConfigMap stay.

`argocd-cmd-params-cm` is read as env vars at pod start. After changing it, restart the
component it applies to:

```bash
kubectl -n argocd rollout restart deploy/argocd-applicationset-controller   # applicationsetcontroller.*
kubectl -n argocd rollout restart deploy/argocd-server                      # server.*
kubectl -n argocd rollout restart statefulset/argocd-application-controller # controller.*
```

## Secrets

None are needed today: the repo is public, and Argo CD writes `argocd-secret`
(admin password, server key) itself. Upstream ships `argocd-secret` with no `data`, and
server-side apply leaves the keys Argo CD wrote alone.

To add one (repo credentials, an OIDC client secret, notification tokens), seal it with the
cluster cert in `extras/kubeseal.pem`, put it in `argocd/secrets/` and list that folder
under `resources:`:

```bash
kubectl create secret generic my-repo -n argocd \
  --from-literal=type=git --from-literal=url=https://github.com/me/private.git \
  --from-literal=username=me --from-literal=password="$TOKEN" \
  --dry-run=client -o yaml \
| kubectl label --local -f - argocd.argoproj.io/secret-type=repository -o yaml \
| kubeseal --cert extras/kubeseal.pem -o yaml \
  > argocd/secrets/repo-private.yaml
```

kubeseal copies the Secret's labels into the SealedSecret's template, so the unsealed
Secret keeps the `secret-type` label Argo CD looks for.

## Upgrade Argo CD

`install/kustomization.yaml` pins master commit `7ee4e49` (reports `v3.7.0+7ee4e49`):
that's what was running at takeover. It's newer than `v3.6.7` and older than `v3.7.0-rc1`.
To upgrade, point the `resources` URL at a release tag, for example
`.../argo-cd/v3.7.0/manifests/install.yaml`. Release manifests reference a versioned image,
so remove the `images:` digest pin in the same commit.

## Safety

- The Argo CD CRDs, the `homelab` AppProject and the root ApplicationSet carry
  `Delete=false`: a prune or a deleted Application doesn't remove them. Deleting
  the Application CRD would delete every Application in the cluster.
- Generated Applications have no `resources-finalizer`: deleting one leaves its
  workloads running.
- Breaking `argocd/` can break Argo CD itself. Check before committing:
  ```bash
  kubectl kustomize argocd > /dev/null
  kubectl kustomize argocd | kubectl diff --server-side --force-conflicts -f -
  ```
