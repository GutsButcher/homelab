# Sealed Secrets

Encrypt Secrets so they're safe to commit to Git. Only the controller in the cluster can decrypt them.

- **Controller**: `sealed-secrets-controller` in `kube-system`, deployed by Argo CD from `infra/sealed-secrets` (kustomize `helmCharts`, chart `2.22.0` → controller `0.41.2`)
- **Public cert**: `infra/sealed-secrets/pub-cert.pem` — anyone can seal with it, offline
- **Private keys**: Secret `sealed-secrets-key*` in `kube-system`, backed up in `pass` at `k8s/sealed-secrets/keys`

> Argo CD needs `kustomize.buildOptions: --enable-helm` in `argocd-cm` to render the chart.

## Install the kubeseal CLI

Match the controller version:

```bash
V=0.41.2
curl -fsSL "https://github.com/bitnami/sealed-secrets/releases/download/v$V/kubeseal-$V-linux-amd64.tar.gz" | tar -xz kubeseal
sudo install -m 755 kubeseal /usr/local/bin/kubeseal && rm kubeseal
```

## Seal a Secret

Run from the repo root. Never apply or commit the plain Secret.

```bash
CERT=infra/sealed-secrets/pub-cert.pem

kubectl create secret generic mysecret -n myapp \
  --from-literal=username=admin \
  --from-literal=password='<value>' \
  --dry-run=client -o yaml \
| kubeseal --cert "$CERT" -o yaml > apps/myapp/base/mysecret-sealed.yaml
```

Commit the file → Argo CD applies it → the controller creates `Secret/mysecret` in `myapp`.

- **Always pass `-n`**: namespace and name are part of the encryption. Renaming or moving the SealedSecret breaks decryption.
- **Keep secrets out of shell history**: start the command with a space, or read the value with `read -rs PW` and use `--from-literal=password="$PW"`.

### Add or change one key in an existing SealedSecret

```bash
echo -n '<value>' | kubectl create secret generic mysecret -n myapp \
  --from-file=api-key=/dev/stdin --dry-run=client -o json \
| kubeseal --cert "$CERT" --merge-into apps/myapp/base/mysecret-sealed.yaml
```

### Scope (optional)

| Flag                     | Decrypts in                 |
| ------------------------ | --------------------------- |
| _(default)_ `strict`     | same namespace **and** name |
| `--scope namespace-wide` | same namespace, any name    |
| `--scope cluster-wide`   | anywhere                    |

## Take over an existing Secret

No downtime: mark the Secret as managed, then commit the sealed version.

```bash
kubectl -n myapp annotate secret mysecret sealedsecrets.bitnami.com/managed="true"
kubectl -n myapp get secret mysecret -o json \
| jq '{apiVersion, kind, type, data, metadata: {name: .metadata.name, namespace: .metadata.namespace}}' \
| kubeseal --cert "$CERT" -o yaml > apps/myapp/base/mysecret-sealed.yaml
```

## Homelab examples

**PostgreSQL**

```bash
kubectl create secret generic postgres-secret -n myapp \
  --from-literal=username=myuser --from-literal=password='<value>' \
  --dry-run=client -o yaml \
| kubeseal --cert "$CERT" -o yaml > apps/myapp/base/myapp/postgres-sealed-secret.yaml
```

**Traefik basic auth**

```bash
htpasswd -nb admin '<value>' > auth
kubectl create secret generic basic-auth -n myapp --from-file=auth --dry-run=client -o yaml \
| kubeseal --cert "$CERT" -o yaml > apps/myapp/prod/myapp/basic-auth-sealed.yaml
rm auth
```

## Backup & restore the keys

Without these keys, every SealedSecret in this repo is unreadable.

```bash
# backup
kubectl -n kube-system get secret -l sealedsecrets.bitnami.com/sealed-secrets-key -o json \
| jq '.items[].metadata |= {name, namespace, labels}' \
| pass insert -m -f k8s/sealed-secrets/keys

# restore on a new cluster: BEFORE Argo CD syncs sealed-secrets
pass show k8s/sealed-secrets/keys | kubectl apply -f -
```

Key renewal is disabled (`keyrenewperiod: "0"`), so one backup stays valid.

## Troubleshooting

| Check                            | Command                                                        |
| -------------------------------- | -------------------------------------------------------------- |
| Why a SealedSecret didn't unseal | `kubectl -n myapp describe sealedsecret mysecret` (see Events) |
| Controller logs                  | `kubectl -n kube-system logs deploy/sealed-secrets-controller` |
| Cert matches the cluster         | `kubeseal --fetch-cert \| diff -q - "$CERT"`                   |

- **`no key could decrypt secret`**: sealed with another cluster's cert, or for a different namespace or name.
- **`kubeseal --fetch-cert` hangs**: the API server can't reach the pod network. Use `--cert "$CERT"`, which never needs the cluster.
