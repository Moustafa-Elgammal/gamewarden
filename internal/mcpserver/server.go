// Package mcpserver is the MCP front door. It turns the gateway's tools into
// MCP tools and sends every call through gateway.Service.Call, so the MCP
// transport gets the same rate limits, caps, signing and audit as any other
// entry point.
//
// The server runs the streamable HTTP transport in stateless mode: each request
// is authenticated on its own and gets a server built for that principal.
// Identity is therefore never carried by a session.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/trace"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
)

// Authenticator resolves the principal of an incoming request. A non-nil error
// means the request is rejected with 401 before any MCP handling. If the error has
// a WWWAuthenticate() string method, that value becomes the WWW-Authenticate header.
type Authenticator func(*http.Request) (core.Principal, error)

// DevAuth trusts the X-Dev-Player header. Development only: pair it with a
// loopback listener. Real token validation arrives with M3.
func DevAuth(tenant string) Authenticator {
	return func(r *http.Request) (core.Principal, error) {
		player := r.Header.Get("X-Dev-Player")
		if player == "" {
			return core.Principal{}, errNoPlayer
		}
		return core.Principal{TenantID: tenant, PlayerID: player}, nil
	}
}

type authError string

func (e authError) Error() string { return string(e) }

const errNoPlayer = authError("set the X-Dev-Player header")

type ctxKey struct{}

// Handler returns the MCP endpoint handler.
func Handler(svc *gateway.Service, auth Authenticator) http.Handler {
	mcpHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		p, _ := r.Context().Value(ctxKey{}).(core.Principal)
		return newServer(svc, svc.Capped(p), r.Context())
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := auth(r)
		if err != nil {
			var ch interface{ WWWAuthenticate() string }
			if errors.As(err, &ch) {
				w.Header().Set("WWW-Authenticate", ch.WWWAuthenticate()) // tells an MCP client where to start OAuth
			}
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// Version is the server version reported to MCP clients in the initialize result. cmd/gateway
// sets it at start to the release version (from -ldflags); tests and other callers get "dev".
var Version = "dev"

// newServer builds the tool set one principal may see. Sensitive tools are not
// listed: they are disabled in v1, and an agent should not be offered them.
//
// reqCtx is the context of the HTTP request that carries the call. Stateless mode has one
// request per call, so when it ends (the client disconnected or gave up) the call is
// abandoned. The SDK does not tie the handler context to it for the protocol versions
// this server speaks (see DECISIONS.md), so the tool handler joins the two itself.
func newServer(svc *gateway.Service, p core.Principal, reqCtx context.Context) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "gamewarden", Version: Version}, nil)
	call := func(ctx context.Context, name string, args json.RawMessage) core.Result {
		ctx, stop := joinCancel(ctx, reqCtx)
		defer stop()
		// The HTTP request's span (with tracing on) is the parent of the call's spans,
		// whatever context the SDK hands the tool handler.
		ctx = trace.ContextWithSpan(ctx, trace.SpanFromContext(reqCtx))
		return svc.Call(ctx, p, name, args)
	}
	listed := map[string]bool{}
	for _, t := range svc.Tools() {
		if t.Tier == core.TierSensitive || !p.Scope.Allows(t.Tier) {
			continue
		}
		name := t.Name
		listed[name] = true
		s.AddTool(&mcp.Tool{
			Name:         name,
			Description:  t.Description,
			InputSchema:  InputSchema(t),
			OutputSchema: outputSchema,
			Annotations:  &mcp.ToolAnnotations{ReadOnlyHint: !t.Tier.IsAction()},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return toResult(call(ctx, name, req.Params.Arguments)), nil
		})
	}
	// The SDK itself refuses a tool that is not listed. Such a call goes through the pipeline first, so
	// that it is counted and recorded like any other. The answer is the same for a tool that is hidden and
	// for one that does not exist. The audit event says which it was.
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if c, ok := req.(*mcp.CallToolRequest); ok && c.Params != nil && !listed[c.Params.Name] {
				switch r := call(ctx, c.Params.Name, c.Params.Arguments); r.Code {
				case "unknown_tool", "tier_disabled", "scope_insufficient":
				default: // for example rate_limited
					return toResult(r), nil
				}
			}
			return next(ctx, method, req)
		}
	})
	return s
}

// outputSchema is one permissive schema shared by every tool. It covers both the success
// and the denial shape, because a denial is returned with isError and a body that has a code
// and no data. Strict clients that validate structuredContent therefore never reject an
// error result. Only "ok" is required; "data" is backend data and may be any JSON value.
var outputSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"ok":      map[string]any{"type": "boolean"},
		"code":    map[string]any{"type": "string"},
		"message": map[string]any{"type": "string"},
		"data":    map[string]any{},
	},
	"required": []string{"ok"},
}

// toResult maps a gateway result onto MCP. Expected failures become tool
// errors (isError) with a machine-readable code, so the agent can read them and
// correct itself. The same body is sent as a JSON text block (which MCP says
// to keep) and as structuredContent. Backend data is passed through unchanged
// and stays untrusted.
func toResult(r core.Result) *mcp.CallToolResult {
	body := map[string]any{"ok": r.OK}
	if r.Code != "" {
		body["code"] = r.Code
	}
	if r.Message != "" {
		body["message"] = r.Message
	}
	if len(r.Data) > 0 {
		body["data"] = json.RawMessage(r.Data)
	}
	text, err := json.Marshal(body)
	if err != nil { // only possible if a connector returned data that is not valid JSON
		return toResult(core.Denied("bad_backend_data", "the game returned data the gateway could not read"))
	}
	return &mcp.CallToolResult{
		IsError:           !r.OK,
		Content:           []mcp.Content{&mcp.TextContent{Text: string(text)}},
		StructuredContent: body,
	}
}

// joinCancel returns a context that keeps ctx's values and is cancelled when either ctx or
// other is done. Call stop to release it.
func joinCancel(ctx, other context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stopAfter := context.AfterFunc(other, cancel)
	return ctx, func() { stopAfter(); cancel() }
}
