package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
)

func TestOmittedTailnetUsesOnlyGrantedTailnet(t *testing.T) {
	server := httptest.NewServer(tailnetHTTP(t, map[string]string{
		"alpha.example": "alpha-device",
		"beta.example":  "beta-device",
		"gamma.example": "gamma-device",
	}))
	defer server.Close()
	h := registryHandlers(t, newAPIStore(t), []config.TailnetSpec{
		{ID: "alpha", Name: "alpha.example", APIURL: server.URL, APIKey: "k"},
		{ID: "beta", Name: "beta.example", APIURL: server.URL, APIKey: "k"},
		{ID: "gamma", Name: "gamma.example", APIURL: server.URL, APIKey: "k"},
	})
	extended := true
	get := func(path string, granted ...string) (int, []byte) {
		var allow access.Allow
		allow.Add(config.Grant{Tailnets: granted})
		router := gin.New()
		router.Use(func(c *gin.Context) {
			access.SetIdentity(c, access.Identity{Login: "ada@example.com", Allow: allow, ExtendedGrants: extended})
		})
		router.GET("/api/devices", h.GetDevices)
		return serveFrom(router, http.MethodGet, path, "10.0.0.1:9", nil)
	}

	// "retired" is granted but not configured, so beta is the only one shown.
	if code, body := get("/api/devices", "beta", "retired"); code != http.StatusOK || !bytes.Contains(body, []byte("beta-device")) {
		t.Fatalf("single granted tailnet = %d %s", code, body)
	}
	if code, body := get("/api/devices?tailnet=alpha", "beta"); code != http.StatusForbidden {
		t.Fatalf("other tailnet = %d %s", code, body)
	}
	if code, body := get("/api/devices", "alpha", "beta"); code != http.StatusBadRequest {
		t.Fatalf("two granted tailnets = %d %s", code, body)
	}
	if code, body := get("/api/devices", "retired"); code != http.StatusForbidden {
		t.Fatalf("no granted tailnet = %d %s", code, body)
	}
	extended = false
	if code, body := get("/api/devices", "beta"); code != http.StatusBadRequest {
		t.Fatalf("without extended grants = %d %s", code, body)
	}
}
