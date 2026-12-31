package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
)

const coverageNote = " Check complete before concluding there was no traffic: it is false when part of the window is older than the stored data or not ingested yet."

// coverageSchemas holds one extended output schema per result type, so the
// SDK's schema cache hits across requests.
var coverageSchemas sync.Map // reflect.Type -> *jsonschema.Schema

// addWindowedTool registers a flow tool whose result carries tailnet, start
// and end, and adds the handlers.DataCoverage fields to that result. Fields
// the result already has are kept.
func addWindowedTool[In, Out any](s *Service, v Viewer, server *mcp.Server, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	tool.Description += coverageNote
	tool.OutputSchema = coverageSchema[Out]()
	mcp.AddTool(server, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, json.RawMessage, error) {
		before := s.h.IngestSnapshot()
		in, only := widenInput(ctx, s, v, in)
		res, out, err := h(ctx, req, in)
		if err != nil {
			return res, nil, err
		}
		merged, err := s.withCoverage(ctx, before, only, out)
		return res, merged, err
	})
}

func coverageSchema[Out any]() *jsonschema.Schema {
	key := reflect.TypeFor[Out]()
	if cached, ok := coverageSchemas.Load(key); ok {
		return cached.(*jsonschema.Schema)
	}
	schema, err := jsonschema.For[Out](nil)
	if err != nil {
		panic(fmt.Sprintf("mcp output schema: %v", err))
	}
	extra, err := jsonschema.For[handlers.DataCoverage](nil)
	if err != nil {
		panic(fmt.Sprintf("mcp coverage schema: %v", err))
	}
	for _, name := range extra.PropertyOrder {
		if _, exists := schema.Properties[name]; !exists {
			schema.Properties[name] = extra.Properties[name]
			schema.PropertyOrder = append(schema.PropertyOrder, name)
		}
	}
	schema.Required = append(schema.Required, extra.Required...)
	cached, _ := coverageSchemas.LoadOrStore(key, schema)
	return cached.(*jsonschema.Schema)
}

func (s *Service) withCoverage(ctx context.Context, before handlers.IngestSnapshot, only *handlers.HourlyOnly, out any) (json.RawMessage, error) {
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	var window struct {
		Tailnet       string    `json:"tailnet"`
		Start         time.Time `json:"start"`
		End           time.Time `json:"end"`
		LookbackStart time.Time `json:"lookbackStart"`
	}
	if err := json.Unmarshal(raw, &window); err != nil {
		return nil, err
	}
	var fields, extra map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	asked, askedEnd := window.Start, window.End
	if only != nil {
		asked, askedEnd = only.RequestedStart, only.RequestedEnd
	} else {
		// The tier may have moved during the read.
		_, _, only = s.h.HourlyOnlyWindow(ctx, window.Tailnet, window.Start, window.End)
	}
	covered := s.h.WindowCoverage(ctx, before, window.Tailnet, asked, askedEnd)
	covered.HourlyOnly = only
	coverage, err := json.Marshal(covered)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(coverage, &extra); err != nil {
		return nil, err
	}
	for name, value := range extra {
		if _, exists := fields[name]; !exists {
			fields[name] = value
		}
	}
	// The tool judged its lookback after reading. Judge it again with the
	// progress from before the read.
	if _, ok := fields["lookbackComplete"]; ok && before[window.Tailnet].Missing(window.LookbackStart, window.Start) {
		fields["lookbackComplete"] = json.RawMessage("false")
	}
	return json.Marshal(fields)
}
