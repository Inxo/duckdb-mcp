package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"
)

// runHTTP starts the MCP Streamable HTTP transport (spec 2025-03-26).
// Single endpoint at /mcp accepts POST requests carrying JSON-RPC.
// If token is non-empty, requests must carry "Authorization: Bearer <token>".
func runHTTP(addr, token, endpoint string, server *Server) error {
	if endpoint == "" {
		endpoint = "/mcp"
	}

	mux := http.NewServeMux()
	handler := func(w http.ResponseWriter, r *http.Request) {
		setCORS(w)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if !authorized(r, token) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="duckdb-mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		switch r.Method {
		case http.MethodGet:
			// Streamable HTTP allows GET for a server→client SSE stream.
			// This server has no out-of-band notifications, so reject.
			http.Error(w, "server-initiated streaming not supported", http.StatusMethodNotAllowed)
			return
		case http.MethodDelete:
			// Session termination — nothing persistent to clean up.
			w.WriteHeader(http.StatusNoContent)
			return
		case http.MethodPost:
			// handled below
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req JSONRPCRequest
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, JSONRPCResponse{
				JSONRPC: "2.0",
				Error:   &JSONRPCError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			return
		}

		// Session header: echo back, or assign a fresh one on initialize.
		if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
			w.Header().Set("Mcp-Session-Id", sid)
		} else if req.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", newSessionID())
		}

		resp := server.handle(req)
		if resp == nil {
			// Notification — per spec, return 202 with no body.
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, http.StatusOK, *resp)
	}

	mux.HandleFunc(endpoint, handler)
	if endpoint != "/" {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Write([]byte("duckdb-mcp\nMCP endpoint: " + endpoint + "\n"))
				return
			}
			http.NotFound(w, r)
		})
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
	}

	authNote := "no auth"
	if token != "" {
		authNote = "Bearer token required"
	}
	log.Printf("DuckDB MCP HTTP server listening on %s%s (%s)", addr, endpoint, authNote)
	return srv.ListenAndServe()
}

func setCORS(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "POST, GET, DELETE, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Mcp-Session-Id, MCP-Protocol-Version, Accept")
	h.Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
	h.Set("Access-Control-Max-Age", "86400")
}

func authorized(r *http.Request, token string) bool {
	if token == "" {
		return true
	}
	authz := r.Header.Get("Authorization")
	if !strings.HasPrefix(authz, "Bearer ") {
		return false
	}
	given := strings.TrimPrefix(authz, "Bearer ")
	return subtle.ConstantTimeCompare([]byte(given), []byte(token)) == 1
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "sess-fallback"
	}
	return hex.EncodeToString(b[:])
}
