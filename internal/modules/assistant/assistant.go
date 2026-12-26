// Package assistant lets an AI assistant use the CRM over the Model Context
// Protocol. Each tool is one call to the server's own API with the caller's
// key, so the same checks, rules and permissions apply.
package assistant

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/fastcrm/qcore/internal/platform"
)

var versions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// Register adds the module to the app.
func Register(app *platform.App) {
	app.Handle("POST", "/mcp", platform.SignedIn, serve)
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Name            string         `json:"name"`
		Arguments       map[string]any `json:"arguments"`
	} `json:"params"`
}

func serve(r *platform.Request) (any, error) {
	var in message
	if err := r.Decode(&in); err != nil {
		return failure(nil, -32700, "send one JSON-RPC message"), nil
	}
	if in.ID == nil { // a notification wants no answer
		return platform.Raw{Status: http.StatusAccepted}, nil
	}
	switch in.Method {
	case "initialize":
		version := in.Params.ProtocolVersion
		if !slices.Contains(versions, version) {
			version = versions[0]
		}
		return success(in.ID, map[string]any{"protocolVersion": version,
			"capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo":   map[string]any{"name": "crm", "version": "1"}}), nil
	case "ping":
		return success(in.ID, map[string]any{}), nil
	case "tools/list":
		return success(in.ID, map[string]any{"tools": list()}), nil
	case "tools/call":
		at := slices.IndexFunc(tools, func(t tool) bool { return t.name == in.Params.Name })
		if at < 0 {
			return failure(in.ID, -32602, "no such tool"), nil
		}
		status, body := call(r, tools[at], in.Params.Arguments)
		return success(in.ID, map[string]any{"isError": status >= 400,
			"content": []any{map[string]any{"type": "text", "text": body}}}), nil
	}
	return failure(in.ID, -32601, "unknown method"), nil
}

func success(id json.RawMessage, result any) any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func failure(id json.RawMessage, code int, text string) any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": text}}
}

// recorder keeps the answer of an inner call.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header            { return r.header }
func (r *recorder) WriteHeader(status int)         { r.status = status }
func (r *recorder) Write(data []byte) (int, error) { return r.body.Write(data) }

// call runs a tool's API request as the caller.
func call(r *platform.Request, t tool, arguments map[string]any) (int, string) {
	path := t.path
	for _, name := range []string{"tab", "id", "email"} {
		if !strings.Contains(path, "{"+name+"}") {
			continue
		}
		value, _ := arguments[name].(string)
		// Nothing that could step outside the route it fills.
		if value == "" || value == "." || value == ".." || strings.Contains(value, "/") {
			return http.StatusBadRequest, name + " is required"
		}
		path = strings.Replace(path, "{"+name+"}", url.PathEscape(value), 1)
	}
	query := url.Values{}
	for _, name := range t.query {
		switch value := arguments[name].(type) {
		case string:
			query.Set(name, value)
		case float64:
			query.Set(name, strconv.Itoa(int(value)))
		}
	}
	var body []byte
	if t.body != "" {
		content, ok := arguments[t.body].(map[string]any)
		if !ok {
			return http.StatusBadRequest, t.body + " must be an object"
		}
		body, _ = json.Marshal(content)
	}
	target := "/v1/t/" + url.PathEscape(r.Tenant.ID) + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	inner, err := http.NewRequestWithContext(r.Context(), t.method, target, bytes.NewReader(body))
	if err != nil {
		return http.StatusBadRequest, "bad arguments"
	}
	inner.Header.Set("Authorization", r.Header.Get("Authorization"))
	inner.RemoteAddr = r.RemoteAddr
	out := &recorder{header: http.Header{}, status: http.StatusOK}
	r.App.ServeHTTP(out, inner)
	return out.status, out.body.String()
}
