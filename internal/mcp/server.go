// Package mcp exposes the app as a Model Context Protocol server over stdio
// (local agents) or streamable HTTP (remote agents). It is a small,
// dependency-free implementation of the tools subset of the spec.
package mcp

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/sam-maryland/fitness/internal/app"
)

// ProtocolVersion is the MCP revision this server implements.
const ProtocolVersion = "2025-06-18"

var supportedVersions = map[string]bool{"2025-06-18": true, "2025-03-26": true, "2024-11-05": true}

// Server dispatches JSON-RPC requests to tools.
type Server struct {
	App     *app.App
	Version string
	tools   map[string]Tool
	list    []Tool
	mu      sync.Mutex // the store is single-writer; serialize calls
}

// NewServer builds a server over the app.
func NewServer(a *app.App, version string) *Server {
	s := &Server{App: a, Version: version, tools: map[string]Tool{}}
	for _, t := range Tools() {
		s.tools[t.Name] = t
		s.list = append(s.list, t)
	}
	return s
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callResult struct {
	Content           []textContent `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

// Handle processes one message. It returns nil for notifications.
func (s *Server) Handle(msg []byte) *response {
	var req request
	if err := json.Unmarshal(msg, &req); err != nil {
		return &response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}}
	}
	if len(req.ID) == 0 { // notification (e.g. notifications/initialized)
		return nil
	}
	resp := &response{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := ProtocolVersion
		if supportedVersions[p.ProtocolVersion] {
			v = p.ProtocolVersion
		}
		resp.Result = map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "workout", "version": s.Version},
			"instructions":    "Training log, plan and coaching rules. Call `today` for daily guidance, `week` for adherence, `trend` for progress, `lift_log`/`lift_next` for strength. Numbers come from deterministic rules; quote their reasons rather than inventing your own.",
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = map[string]any{"tools": s.list}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			resp.Error = &rpcError{-32602, "invalid params"}
			return resp
		}
		t, ok := s.tools[p.Name]
		if !ok {
			resp.Error = &rpcError{-32602, fmt.Sprintf("unknown tool %q", p.Name)}
			return resp
		}
		s.mu.Lock()
		out, err := t.handler(s.App, p.Arguments)
		s.mu.Unlock()
		if err != nil {
			// Tool errors go back as results so the model can read and correct them.
			resp.Result = callResult{Content: []textContent{{"text", err.Error()}}, IsError: true}
			return resp
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		cr := callResult{Content: []textContent{{"text", string(b)}}}
		// structuredContent must be an object; wrap other shapes.
		var probe any
		_ = json.Unmarshal(b, &probe)
		if _, isObj := probe.(map[string]any); isObj {
			cr.StructuredContent = json.RawMessage(b)
		} else {
			cr.StructuredContent = map[string]any{"result": json.RawMessage(b)}
		}
		resp.Result = cr
	default:
		resp.Error = &rpcError{-32601, "method not found: " + req.Method}
	}
	return resp
}

// ServeStdio speaks newline-delimited JSON-RPC on r/w until r closes.
func (s *Server) ServeStdio(r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20) // ingest batches can be large
	enc := json.NewEncoder(w)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		if resp := s.Handle(line); resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}

// HTTPHandler serves streamable HTTP at one endpoint. Every request gets a
// plain JSON response (no SSE), which the spec allows. If token is set,
// requests must carry "Authorization: Bearer <token>".
func (s *Server) HTTPHandler(token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" {
			want := "Bearer " + token
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(want)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "POST only (this server does not open SSE streams)", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp := s.Handle(body)
		if resp == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
}
