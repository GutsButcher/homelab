// grafana-docs-mcp serves the four tools of github.com/grafana/mcp-doc-server
// (search_docs, get_doc_outline, get_doc, list_products) over MCP streamable HTTP,
// so it can run as one shared pod instead of a stdio process per client.
//
// Upstream only ships a stdio server; this file is the whole difference. The tools,
// the index and the grafana.com allowlist are upstream's, imported unchanged.
//
// Environment:
//
//	LISTEN_ADDR      default :8080
//	MCP_AUTH_TOKEN   if set, /mcp requires "Authorization: Bearer <token>"
//	DOCS_INDEX_URL   default https://grafana.com/llms-full.txt (HTTPS only)
//	INDEX_REFRESH    reload the index this often (Go duration), default 24h, 0 = never
//
// Endpoints: /mcp (MCP), /healthz (200 once the index is loaded).
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/grafana/mcp-doc-server/pkg/grafanadocs"
	mcpadapter "github.com/grafana/mcp-doc-server/pkg/grafanadocs/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const upstreamModule = "github.com/grafana/mcp-doc-server"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Reported to clients in the MCP initialize response.
	version := upstreamVersion()
	log.Printf("grafana-docs-mcp, %s %s", upstreamModule, version)

	addr := getenv("LISTEN_ADDR", ":8080")
	indexURL := getenv("DOCS_INDEX_URL", grafanadocs.DefaultIndexURL)
	token := os.Getenv("MCP_AUTH_TOKEN")
	refresh, err := time.ParseDuration(getenv("INDEX_REFRESH", "24h"))
	if err != nil {
		log.Fatalf("INDEX_REFRESH: %v", err)
	}

	// The upstream adapter binds the index when the MCP server is built, so a refresh
	// builds a new handler and swaps it in. Stateless mode keeps no sessions, so
	// requests in flight on the old handler finish normally.
	var handler atomic.Pointer[http.Handler]
	load := func() error {
		log.Printf("loading index from %s", indexURL)
		idx, err := grafanadocs.LoadIndex(ctx, indexURL)
		if err != nil {
			return err
		}
		log.Printf("index loaded: %d entries, %d products", idx.EntryCount(), len(idx.Products()))
		var h http.Handler = server.NewStreamableHTTPServer(
			mcpadapter.NewMCPServer(idx, version),
			server.WithStateLess(true),
		)
		handler.Store(&h)
		return nil
	}
	if err := load(); err != nil {
		log.Fatalf("failed to load index: %v", err)
	}
	if refresh > 0 {
		go func() {
			t := time.NewTicker(refresh)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if err := load(); err != nil {
						log.Printf("index refresh failed, keeping the previous index: %v", err)
					}
				}
			}
		}()
	}

	mcp := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*handler.Load()).ServeHTTP(w, r)
	})
	mux := http.NewServeMux()
	mux.Handle("/mcp", requireToken(token, mcp))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok\n"))
	})

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	if token == "" {
		log.Printf("MCP_AUTH_TOKEN is not set: /mcp is open to anyone who can reach it")
	}
	log.Printf("listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server error: %v", err)
	}
}

func requireToken(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// upstreamVersion is the mcp-doc-server release pinned in go.mod, read from the
// build info so it can't drift from what was actually compiled in.
func upstreamVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range bi.Deps {
			if dep.Path == upstreamModule {
				return strings.TrimPrefix(dep.Version, "v")
			}
		}
	}
	return "unknown"
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
