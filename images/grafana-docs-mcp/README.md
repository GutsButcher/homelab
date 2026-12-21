# grafana-docs-mcp image

[grafana/mcp-doc-server](https://github.com/grafana/mcp-doc-server) only speaks stdio and
ships no image. `main.go` imports its four tools unchanged and serves them over MCP
streamable HTTP, so one pod serves every client. Deployed by
`applications/mcp-servers/grafana-docs/`.

Image: `docker.io/gwynbliedd/grafana-docs-mcp`. Tag = the upstream release in `go.mod`;
a change to `main.go` alone gets a suffix (`1.0.0-1`, `1.0.0-2`, ...).

## Build and push

Needs Go ≥ 1.26.5 and [ko](https://ko.build/install/), logged in to Docker Hub once with a
[personal access token](https://app.docker.com/settings/personal-access-tokens) (Read & Write):

```bash
ko login index.docker.io -u gwynbliedd --password-stdin   # paste the token, Enter, Ctrl-D

cd images/grafana-docs-mcp
KO_DOCKER_REPO=docker.io/gwynbliedd/grafana-docs-mcp \
  ko build --bare --sbom=none --tags 1.0.0 .
```

Then set the same tag in `applications/mcp-servers/grafana-docs/deployment.yaml`.

## Upgrade upstream

```bash
cd images/grafana-docs-mcp
go get github.com/grafana/mcp-doc-server@vX.Y.Z && go mod tidy
```

Build with `--tags X.Y.Z`, then bump the Deployment. The version clients see comes from
`go.mod`, so there's nothing else to change.

## Run locally

```bash
MCP_AUTH_TOKEN=test go run .
curl -s localhost:8080/mcp -H 'Authorization: Bearer test' \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_docs","arguments":{"query":"loki retention","limit":2}}}'
```

Settings (env): `LISTEN_ADDR` (`:8080`), `MCP_AUTH_TOKEN` (unset = no auth),
`DOCS_INDEX_URL`, `INDEX_REFRESH` (`24h`; `0` = load once). See the top of `main.go`.
