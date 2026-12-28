package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Controller is everything Claude is allowed to do. Nothing else is reachable.
type Controller interface {
	Monitors() string
	Off(which string) (string, error)
	On(which string) (string, error)
	ListApps(filter string) (string, error)
	OpenApp(name string) (string, error)
}

type M = map[string]any

const instructions = "Controls the user's own Windows PC while their Commandeer app is running. " +
	"Normally one monitor always stays on, and asking for the other one swaps them. The user can allow blacking out every monitor in the app's own settings; no tool can change that. " +
	"open_app only starts an app or game. For clicking or typing inside it, use Claude's own computer use feature, if it is available."

func tools() []M {
	str := func(d string) M { return M{"type": "string", "description": d} }
	tool := func(name, title, desc string, props M, req []string, readOnly bool) M {
		if req == nil {
			req = []string{}
		}
		return M{"name": name, "title": title, "description": desc,
			"inputSchema": M{"type": "object", "properties": props, "required": req, "additionalProperties": false},
			"annotations": M{"title": title, "readOnlyHint": readOnly, "destructiveHint": false, "openWorldHint": false}}
	}
	return []M{
		tool("list_monitors", "List monitors", "List the connected monitors and say which one is black, if any.", M{}, nil, true),
		tool("turn_monitor_off", "Turn monitor off", "Cover a monitor with solid black. Unless the user has allowed blacking out every monitor in the app's settings, one always stays on: if the other is already black, it comes back first. Use both only when the user asks for that.",
			M{"monitor": str("A name from list_monitors, or left, right, middle, top, bottom, main, both, all, or a number counted from the left")}, []string{"monitor"}, false),
		tool("turn_monitor_on", "Turn monitors on", "Bring blacked-out monitors back.", M{"monitor": str("Optional: which one. Leave out for all of them")}, nil, false),
		tool("list_apps", "List apps", "List apps and games installed on the PC.", M{"filter": str("Optional part of a name")}, nil, true),
		tool("open_app", "Open app", "Open an installed app or game by name. If several match, returns the names to choose from.",
			M{"name": str("App or game name, such as Steam")}, []string{"name"}, false),
	}
}

func callTool(c Controller, name string, a map[string]any) (string, error) {
	s := func(k string) string { v, _ := a[k].(string); return v }
	switch name {
	case "list_monitors":
		return c.Monitors(), nil
	case "turn_monitor_off":
		w := s("monitor")
		if n, ok := a["monitor"].(float64); ok {
			w = fmt.Sprint(int(n))
		}
		return c.Off(w)
	case "turn_monitor_on":
		return c.On(s("monitor"))
	case "list_apps":
		return c.ListApps(s("filter"))
	case "open_app":
		return c.OpenApp(s("name"))
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

// newServer adds limits, so slow or oversized requests can't tie up the app.
func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      90 * time.Second, // finding apps can take a while
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
	}
}

// handler serves MCP (Streamable HTTP, plain JSON replies) at the secret path only.
func handler(token func() string, c Controller, onUse func(string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "/" + token() + "/mcp"
		if subtle.ConstantTimeCompare([]byte(strings.TrimSuffix(r.URL.Path, "/")), []byte(want)) != 1 {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		reply := func(code int, m M) { w.WriteHeader(code); json.NewEncoder(w).Encode(m) }

		var q struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ProtocolVersion string         `json:"protocolVersion"`
				Name            string         `json:"name"`
				Arguments       map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if json.Unmarshal(body, &q) != nil {
			reply(400, M{"jsonrpc": "2.0", "id": nil, "error": M{"code": -32700, "message": "parse error"}})
			return
		}
		if len(q.ID) == 0 || q.Method == "" { // notification or response
			w.WriteHeader(http.StatusAccepted)
			return
		}
		ok := func(res M) { reply(200, M{"jsonrpc": "2.0", "id": q.ID, "result": res}) }
		switch q.Method {
		case "initialize":
			v := "2025-06-18"
			switch q.Params.ProtocolVersion {
			case "2025-03-26", "2025-06-18", "2025-11-25":
				v = q.Params.ProtocolVersion
			}
			onUse("Claude connected")
			ok(M{"protocolVersion": v, "capabilities": M{"tools": M{}},
				"serverInfo":   M{"name": "commandeer", "title": "Commandeer", "version": version},
				"instructions": instructions})
		case "ping":
			ok(M{})
		case "tools/list":
			ok(M{"tools": tools()})
		case "tools/call":
			text, err := callTool(c, q.Params.Name, q.Params.Arguments)
			if err != nil {
				text = err.Error()
			}
			onUse("Claude: " + text)
			ok(M{"content": []M{{"type": "text", "text": text}}, "isError": err != nil})
		default:
			reply(200, M{"jsonrpc": "2.0", "id": q.ID, "error": M{"code": -32601, "message": "method not found"}})
		}
	})
}
