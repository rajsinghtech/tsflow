package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rajsinghtech/tsflow/backend/internal/accesslog"
)

// loggedFields are the arguments and result fields the access log lifts out.
type loggedFields struct {
	Tailnet  string `json:"tailnet"`
	Start    string `json:"start"`
	End      string `json:"end"`
	Lookback string `json:"lookback"`
}

func readLoggedFields(raw []byte) loggedFields {
	var f loggedFields
	// A field of another type leaves that field empty and fills the rest.
	_ = json.Unmarshal(raw, &f)
	return f
}

// sensitiveTool reports whether a tool is logged in sensitive mode. Matching on
// the name also covers attempts by viewers the tool is hidden from.
func sensitiveTool(name string) bool {
	return name == "user_last_login" || strings.Contains(name, "audit") ||
		strings.Contains(name, "export") || strings.Contains(name, "policy")
}

// accessLog notes each tools/call on the request's access log record. The
// tailnet and window come from the result, which holds what the tool
// resolved; a failed call falls back to its arguments.
func (s *Service) accessLog(rec *accesslog.Record, v Viewer) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := req.(*mcp.CallToolRequest)
			if !ok || call.Params == nil {
				return next(ctx, method, req)
			}
			res, err := next(ctx, method, req)

			fields := readLoggedFields(call.Params.Arguments)
			entry := accesslog.ToolCall{
				Tool:      call.Params.Name,
				Args:      call.Params.Arguments,
				Failed:    err != nil,
				Sensitive: sensitiveTool(call.Params.Name),
			}
			if r, ok := res.(*mcp.CallToolResult); ok && r != nil && err == nil {
				entry.Failed = r.IsError
				if !r.IsError && r.StructuredContent != nil {
					raw, ok := r.StructuredContent.(json.RawMessage)
					if !ok {
						raw, _ = json.Marshal(r.StructuredContent)
					}
					got := readLoggedFields(raw)
					override(&fields.Tailnet, got.Tailnet)
					override(&fields.Start, got.Start)
					override(&fields.End, got.End)
					override(&fields.Lookback, got.Lookback)
				}
			}
			if entry.Failed && err == nil && len(entry.Args) > 0 {
				entry.Accepted = acceptedArgs(ctx, next, call)
			}
			if entry.Failed && fields.Tailnet == "" && err == nil {
				if b, bindErr := s.bind(v, ""); bindErr == nil {
					fields.Tailnet = b.ID
				}
			}
			entry.Tailnet, entry.Start, entry.End, entry.Lookback = fields.Tailnet, fields.Start, fields.End, fields.Lookback
			rec.AddToolCall(entry)
			return res, err
		}
	}
}

func override(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

// acceptedArgs reads the argument names from the tool's input schema. A
// successful call passed that schema, which refuses unknown names; a failed
// one may carry any.
func acceptedArgs(ctx context.Context, next mcp.MethodHandler, call *mcp.CallToolRequest) map[string]bool {
	res, err := next(ctx, "tools/list", &mcp.ListToolsRequest{Session: call.Session, Extra: call.Extra, Params: &mcp.ListToolsParams{}})
	if err != nil {
		return nil
	}
	list, ok := res.(*mcp.ListToolsResult)
	if !ok || list == nil {
		return nil
	}
	for _, tool := range list.Tools {
		if tool.Name != call.Params.Name {
			continue
		}
		schema, ok := tool.InputSchema.(*jsonschema.Schema)
		if !ok || schema == nil {
			return nil
		}
		names := make(map[string]bool, len(schema.Properties))
		for name := range schema.Properties {
			names[name] = true
		}
		return names
	}
	return nil
}
