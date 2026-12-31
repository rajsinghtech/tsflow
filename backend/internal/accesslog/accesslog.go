// Package accesslog writes one JSON line per API or MCP request naming who
// read what.
package accesslog

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
)

const maxField = 256

// ToolCall is one MCP tools/call made inside a request.
type ToolCall struct {
	Tool     string
	Tailnet  string
	Start    string
	End      string
	Lookback string
	Args     json.RawMessage
	// Accepted names the arguments the tool takes. Nil means every
	// argument of a successful call was accepted; a failed call without it
	// keeps only a few.
	Accepted  map[string]bool
	Failed    bool
	Sensitive bool
}

// Record collects what handlers learn while serving one request.
type Record struct {
	mu      sync.Mutex
	tailnet string
	calls   []ToolCall
}

type recordKey struct{}

// From returns the record of the request, or nil when it is not logged.
func From(ctx context.Context) *Record {
	r, _ := ctx.Value(recordKey{}).(*Record)
	return r
}

// SetTailnet notes the tailnet the request resolved to.
func SetTailnet(ctx context.Context, id string) {
	if r := From(ctx); r != nil {
		r.mu.Lock()
		r.tailnet = id
		r.mu.Unlock()
	}
}

// AddToolCall notes an MCP tool call.
func (r *Record) AddToolCall(call ToolCall) {
	r.mu.Lock()
	r.calls = append(r.calls, call)
	r.mu.Unlock()
}

// SensitiveRoute reports whether a route is logged in sensitive mode: audit
// reads, exports and the policy file.
func SensitiveRoute(path string) bool {
	return strings.HasPrefix(path, "/api/audit/") || path == "/api/policy" || strings.HasSuffix(path, "/export")
}

// Middleware logs /api and /mcp requests to out. With all false it logs only
// sensitive reads. It must run outside the access middleware, whose identity
// it reads once the request is done.
func Middleware(out io.Writer, all bool) gin.HandlerFunc {
	logger := slog.New(slog.NewJSONHandler(out, nil))
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		isMCP := path == "/mcp"
		if !isMCP && (!strings.HasPrefix(path, "/api/") || path == "/api/health") {
			c.Next()
			return
		}
		if !all && !isMCP && !SensitiveRoute(path) {
			c.Next()
			return
		}
		started := time.Now()
		rec := &Record{}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), recordKey{}, rec))

		status := 0
		defer func() {
			p := recover()
			if p != nil {
				status = http.StatusInternalServerError
			} else {
				status = c.Writer.Status()
			}
			write(logger, c, rec, status, time.Since(started), all, isMCP)
			if p != nil {
				panic(p)
			}
		}()
		c.Next()
	}
}

func write(logger *slog.Logger, c *gin.Context, rec *Record, status int, took time.Duration, all, isMCP bool) {
	ident, _ := access.FromGin(c)
	attrs := []slog.Attr{
		slog.String("method", c.Request.Method),
		slog.String("path", clip(c.Request.URL.Path, maxField)),
	}
	attrs = add(attrs, "route", c.FullPath())
	attrs = append(attrs,
		slog.Int("status", status),
		slog.Float64("duration_ms", float64(took.Microseconds())/1000),
		slog.String("client_ip", c.ClientIP()),
		slog.String("login", clip(ident.Login, maxField)),
	)
	attrs = add(attrs, "node", ident.Node)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !isMCP {
		q := c.Request.URL.Query()
		tailnet := rec.tailnet
		if tailnet == "" {
			tailnet = strings.TrimSpace(q.Get("tailnet"))
		}
		attrs = add(attrs, "tailnet", tailnet)
		for _, key := range []string{"start", "end", "since", "lookback"} {
			attrs = add(attrs, key, q.Get(key))
		}
		attrs = queryAttrs(attrs, q)
		logger.LogAttrs(context.Background(), slog.LevelInfo, "access", attrs...)
		return
	}
	if len(rec.calls) == 0 {
		if all {
			logger.LogAttrs(context.Background(), slog.LevelInfo, "access", attrs...)
		}
		return
	}
	for _, call := range rec.calls {
		if !all && !call.Sensitive {
			continue
		}
		line := append(attrs[:len(attrs):len(attrs)], slog.String("mcp_tool", clip(call.Tool, maxField)))
		line = add(line, "tailnet", call.Tailnet)
		line = add(line, "start", call.Start)
		line = add(line, "end", call.End)
		line = add(line, "lookback", call.Lookback)
		line = argsAttr(line, call.Args, call.Accepted, call.Failed && call.Accepted == nil)
		if call.Failed {
			line = append(line, slog.Bool("mcp_failed", true))
		}
		logger.LogAttrs(context.Background(), slog.LevelInfo, "access", line...)
	}
}

func add(attrs []slog.Attr, key, value string) []slog.Attr {
	if value = strings.TrimSpace(value); value == "" {
		return attrs
	}
	return append(attrs, slog.String(key, clip(value, maxField)))
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}
