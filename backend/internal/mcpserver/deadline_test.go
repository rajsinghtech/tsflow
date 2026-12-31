package mcpserver

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestToolDeadline(t *testing.T) {
	var deadline time.Time
	var ok bool
	h := toolDeadline(func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
		deadline, ok = ctx.Deadline()
		return nil, nil
	})
	h(context.Background(), "tools/call", nil)
	if !ok || time.Until(deadline) > toolTimeout {
		t.Errorf("tools/call deadline = %v, %v", deadline, ok)
	}
	h(context.Background(), "tools/list", nil)
	if ok {
		t.Error("tools/list got a deadline")
	}
}
