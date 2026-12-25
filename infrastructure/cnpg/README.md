# CloudNativePG

One operator, one shared PostgreSQL cluster, one database + role per app, backed up to
RustFS.

| What | Where |
|---|---|
| Operator + Barman Cloud plugin (charts, CRDs included) | `cnpg-system`, `kustomization.yaml` |
| Cluster `postgres` (PostgreSQL 19, primary + 1 replica, one per node) | `postgres`, `cluster/cluster.yaml` |
| Backups: WAL archive + daily base backup, 14 days | `postgres`, `cluster/objectstore.yaml`, `cluster/scheduledbackup.yaml` |
| Per-app database + role | `postgres`, `cluster/<app>.yaml` |

One Application (`infrastructure-cnpg`). Sync waves order it, set by kind in
`cluster/kustomization.yaml`: operator and plugin (0), then Secrets and `ObjectStore`
(1), the `Cluster` (2), then `Database`, `DatabaseRole` and `ScheduledBackup` (3).

Needs cert-manager (`infrastructure/cert-manager`) for the plugin's certificates, and
RustFS (`infrastructure/rustfs`) to store the backups.

## Connect an app

| | |
|---|---|
| Host (read-write) | `postgres-rw.postgres.svc.cluster.local` |
| Host (read-only, replica) | `postgres-ro.postgres.svc.cluster.local` |
| Port | `5432` |
| Database / user | `<app>` |
| Password | Secret `<app>-db` in the app's namespace, keys `username` / `password` |

## Add a database

A `Database` and `DatabaseRole` must sit in the cluster's namespace, but the app needs
the password in its own namespace. So the password is sealed twice, once per namespace.

Use the app name for the database and role: letters, digits and `_`.

1. Seal the password for both namespaces (generated, never displayed):

   ```bash
   APP=<app>
   PW=$(openssl rand -hex 24)
   for NS in postgres $APP; do
     printf '%s' "$PW" | kubectl create secret generic $APP-db -n $NS \
       --type=kubernetes.io/basic-auth --from-literal=username=$APP --from-file=password=/dev/stdin \
       --dry-run=client -o yaml | kubeseal --cert extras/kubeseal.pem --format yaml
     echo ---
   done > /tmp/$APP-db-sealed.yaml
   unset PW
   ```

   Split the output: the `postgres` document goes to
   `infrastructure/cnpg/cluster/$APP-db-sealed.yaml`, the other to
   `applications/$APP/$APP-db-sealed.yaml`. Delete `/tmp/$APP-db-sealed.yaml`.

2. `infrastructure/cnpg/cluster/<app>.yaml`:

   ```yaml
   apiVersion: postgresql.cnpg.io/v1
   kind: DatabaseRole
   metadata:
     name: <app>
   spec:
     cluster:
       name: postgres
     name: <app>
     login: true
     password:
       mode: secret
       secret: <app>-db
   ---
   apiVersion: postgresql.cnpg.io/v1
   kind: Database
   metadata:
     name: <app>
   spec:
     cluster:
       name: postgres
     name: <app>
     owner: <app>
   ```

3. List `<app>.yaml` and `<app>-db-sealed.yaml` in `cluster/kustomization.yaml`, and the
   app's own sealed file in `applications/<app>/kustomization.yaml`. No sync-wave
   annotations needed: `cluster/kustomization.yaml` sets them by kind.
4. Check, commit, push. The database and the app can go in the same push, but a
   **new** app does not wait for its database: the ApplicationSet syncs a brand-new
   Application as soon as it creates it, before the infrastructure step has noticed
   the change. Its pods fail to log in for the minute or so until the `Database`
   exists (vaultwarden restarted twice on 2026-12-18; wallabag's init container
   waited), then recover. An app that already exists does wait for the
   infrastructure step. To avoid the restarts, push the database first and the app
   once `infrastructure-cnpg` is Healthy again.

   ```bash
   kubectl kustomize --enable-helm --load-restrictor LoadRestrictionsNone infrastructure/cnpg
   ```

### Remove a database

Deleting the `Database` / `DatabaseRole` manifests leaves the database and role in
PostgreSQL (reclaim policy `retain`). To drop them, first set `ensure: absent` on the
`Database` and `databaseRoleReclaimPolicy: delete` on the `DatabaseRole` (it doesn't
support `ensure: absent`) and push. Once the database is gone, delete the files and push
again: that drops the role.

## Upgrades

| What | How |
|---|---|
| Operator | `version` in `kustomization.yaml`. The chart's `appVersion` is the operator release. Read its release notes. Running pods are not restarted (`ENABLE_INSTANCE_MANAGER_INPLACE_UPDATES`). |
| PostgreSQL minor (19.0 → 19.x) | `imageName` in `cluster/cluster.yaml`. Rolling: replica first, then switchover, a few seconds of downtime. |
| PostgreSQL major (19 → 20) | `imageName`, same line. The operator runs `pg_upgrade` in place. All instances are down while it runs, and a successful upgrade can't be rolled back: take a backup first (below). |
| Barman Cloud plugin | its `version` in `kustomization.yaml`. Expect the instances to roll (replica first, then switchover): the plugin's sidecar runs inside them. |

Current image tags: the `major:` entries of
[catalog-standard-trixie.yaml](https://github.com/cloudnative-pg/artifacts/blob/main/image-catalogs/catalog-standard-trixie.yaml).

## Backups

Every database in the cluster, to RustFS bucket `cnpg-backups` (`cnpg-backups/postgres/`):

- **WAL archive**, continuous: the plugin's sidecar ships each WAL segment as soon as
  PostgreSQL finishes it.
- **Base backup**, daily at 03:00 UTC (`cluster/scheduledbackup.yaml`).
- **Retention** 14 days (`cluster/objectstore.yaml`): restores can go back to any point
  in that window.

```bash
kubectl get backups -n postgres                        # one per day, plus on-demand ones
kubectl get cluster postgres -n postgres -o jsonpath='{.status.conditions[?(@.type=="ContinuousArchiving")]}'; echo
```

On demand, e.g. before a major upgrade (kubectl-cnpg plugin):

```bash
kubectl cnpg backup postgres -n postgres --method plugin --plugin-name barman-cloud.cloudnative-pg.io
```

### Restore

A restore is a **new** Cluster that bootstraps from the object store, next to
`postgres`, which keeps running. Then point apps at it, or copy data back with
`pg_dump`. Add a file like this to `cluster/` and list it:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: postgres-restore
spec:
  instances: 1
  imageName: <same as cluster.yaml>
  storage:
    storageClass: local-path
    size: 10Gi
  bootstrap:
    recovery:
      source: postgres
      # Point in time instead of the latest state:
      # recoveryTarget:
      #   targetTime: "2026-12-18 10:00:00+00"
  externalClusters:
    - name: postgres
      plugin:
        name: barman-cloud.cloudnative-pg.io
        parameters:
          barmanObjectName: rustfs
          serverName: postgres
```

It doesn't archive its own WAL, so it can't write over `postgres`'s backups. Remove it
when done by deleting the file and pushing: unlike `postgres`, it has no prune
protection, so Argo CD deletes it, and the operator deletes its volume.

Docs: https://cloudnative-pg.io/plugin-barman-cloud/docs/usage/#restoring-a-cluster

### Where the backups live

RustFS keeps them on one local-path volume on worker01. That protects against deleted
or corrupted data and failed upgrades, not against losing worker01's disk together with
the primary (the replica on gwynbliedd would still have the data). For an off-cluster
copy, add a second `ObjectStore` (e.g. Cloudflare R2) as a replica destination.

## Monitoring

Alloy (`infrastructure/k8s-monitoring`) scrapes each instance's metrics (`cnpg_*`, port
9187) into Mimir, found through the annotations in `cluster/cluster.yaml`
(`inheritedMetadata`). No alerts yet.

## Protections

- The CRDs, the `Cluster` and both namespaces carry `Prune=false` (CRDs and `Cluster`
  also `Delete=false`). Deleting the `Cluster` makes the operator delete its PVCs, and
  `local-path` deletes the data with them. Same for RustFS's PVC: it holds the backups.
- `local-path` pins each instance's data to its node, and can't grow a volume.

## Troubleshoot

```bash
kubectl get cluster,databases,databaseroles -n postgres
kubectl describe cluster postgres -n postgres
kubectl get pods -n postgres -o wide
kubectl logs -n cnpg-system deploy/cnpg-controller-manager
kubectl logs -n cnpg-system deploy/barman-cloud            # the plugin
kubectl logs -n postgres postgres-1 -c plugin-barman-cloud # an instance's sidecar: archiving, backups
# psql as postgres, on the primary
kubectl exec -it -n postgres $(kubectl get cluster postgres -n postgres -o jsonpath='{.status.currentPrimary}') -c postgres -- psql
```

The `kubectl cnpg` plugin (`kubectl cnpg status postgres -n postgres`) gives a fuller
view: https://cloudnative-pg.io/documentation/current/kubectl-plugin/
