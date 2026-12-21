"""Serve awslabs' AWS Documentation MCP server over streamable HTTP.

Upstream's entrypoint only starts stdio. This imports the same server object, tools
unchanged, and adds a bearer token check and /healthz. Runs in the upstream image.
"""

import os
import secrets

import uvicorn
from awslabs.aws_documentation_mcp_server.server_aws import mcp
from starlette.responses import PlainTextResponse

EXPECTED = f"Bearer {os.environ['MCP_AUTH_TOKEN']}".encode()

# Stateless: no sessions, so restarts and extra replicas don't break clients.
# host only controls the localhost-only Host header check; the token replaces it.
mcp_app = mcp.streamable_http_app(stateless_http=True, json_response=True, host="0.0.0.0")


async def app(scope, receive, send):
    if scope["type"] == "http":
        if scope["path"] == "/healthz":
            return await PlainTextResponse("ok\n")(scope, receive, send)
        sent = dict(scope["headers"]).get(b"authorization", b"")
        if not secrets.compare_digest(sent, EXPECTED):
            return await PlainTextResponse("unauthorized\n", 401)(scope, receive, send)
    await mcp_app(scope, receive, send)


if __name__ == "__main__":
    uvicorn.run(app, host="0.0.0.0", port=int(os.getenv("PORT", "8080")), access_log=False)
