# CloudNativePG

One operator, one shared PostgreSQL cluster, one database + role per app.

| What | Where |
|---|---|
| Operator (chart, CRDs included) | `cnpg-system`, `kustomization.yaml` |
| Cluster `postgres` (PostgreSQL 19, primary + 1 replica, one per node) | `postgres`, `cluster/cluster.yaml` |
| Per-app database + role | `postgres`, `cluster/<app>.yaml` |

One Application (`infrastructure-cnpg`). The operator syncs in wave 0, everything in
`cluster/` in wave 1, once the operator and its webhook are up.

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
   app's own sealed file in `applications/<app>/kustomization.yaml`.
4. Check, commit, push. The database and the app can go in the same push: the
   infrastructure step runs first, and Argo CD holds it until the `Database` is applied.

   ```bash
   kubectl kustomize --enable-helm --load-restrictor LoadRestrictionsNone infrastructure/cnpg
   ```

### Remove a database

Deleting the `Database` / `DatabaseRole` manifests leaves the database and role in
PostgreSQL (reclaim policy `retain`). To drop them, first set `ensure: absent` on both
and push, then delete the files.

## Upgrades

| What | How |
|---|---|
| Operator | `version` in `kustomization.yaml`. The chart's `appVersion` is the operator release. Read its release notes. Running pods are not restarted (`ENABLE_INSTANCE_MANAGER_INPLACE_UPDATES`). |
| PostgreSQL minor (19.0 → 19.x) | `imageName` in `cluster/cluster.yaml`. Rolling: replica first, then switchover, a few seconds of downtime. |
| PostgreSQL major (19 → 20) | `imageName`, same line. The operator runs `pg_upgrade` in place. All instances are down while it runs, and a successful upgrade can't be rolled back: dump first (below). |

Current image tags: the `major:` entries of
[catalog-standard-trixie.yaml](https://github.com/cloudnative-pg/artifacts/blob/main/image-catalogs/catalog-standard-trixie.yaml).

Dump everything (no backups are configured yet, see below):

```bash
PRIMARY=$(kubectl get cluster postgres -n postgres -o jsonpath='{.status.currentPrimary}')
kubectl exec -n postgres $PRIMARY -c postgres -- pg_dumpall > postgres-$(date +%F).sql
```

## Not set up yet

- **Backups.** CNPG 1.31 removed the built-in Barman support. Backups now need the
  Barman Cloud plugin and an S3-compatible bucket.
- **Monitoring.** No Prometheus operator in the cluster, so no `PodMonitor`.

## Protections

- The CRDs, the `Cluster` and both namespaces carry `Prune=false` (CRDs and `Cluster`
  also `Delete=false`). Deleting the `Cluster` makes the operator delete its PVCs, and
  `local-path` deletes the data with them.
- `local-path` pins each instance's data to its node, and can't grow a volume.

## Troubleshoot

```bash
kubectl get cluster,databases,databaseroles -n postgres
kubectl describe cluster postgres -n postgres
kubectl get pods -n postgres -o wide
kubectl logs -n cnpg-system deploy/cnpg-controller-manager
# psql as postgres, on the primary
kubectl exec -it -n postgres $(kubectl get cluster postgres -n postgres -o jsonpath='{.status.currentPrimary}') -c postgres -- psql
```

The `kubectl cnpg` plugin (`kubectl cnpg status postgres -n postgres`) gives a fuller
view: https://cloudnative-pg.io/documentation/current/kubectl-plugin/
