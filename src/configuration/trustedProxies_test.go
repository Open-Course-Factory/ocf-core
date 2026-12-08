package config

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// The address the rate limits count is the visitor's: a client cannot name
// one in X-Forwarded-For, only the proxies in front of ocf-core can.
func TestTrustProxies_ClientIPComesFromTheClusterProxiesOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clientIP := func(remote, forwarded string) string {
		r := gin.New()
		if err := TrustProxies(r); err != nil {
			t.Fatal(err)
		}
		var got string
		r.GET("/", func(c *gin.Context) { got = c.ClientIP() })
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = remote
		req.Header.Set("X-Forwarded-For", forwarded)
		r.ServeHTTP(httptest.NewRecorder(), req)
		return got
	}

	if got := clientIP("203.0.113.5:4000", "198.51.100.1"); got != "203.0.113.5" {
		t.Fatalf("a client talking to ocf-core directly named its own address: %s", got)
	}
	if got := clientIP("100.64.3.7:4000", "198.51.100.9, 203.0.113.5"); got != "203.0.113.5" {
		t.Fatalf("behind the ingress, the address it saw is the client's: %s", got)
	}
	t.Setenv("TRUSTED_PROXIES", "192.0.2.10")
	if got := clientIP("100.64.3.7:4000", "203.0.113.5"); got != "100.64.3.7" {
		t.Fatalf("TRUSTED_PROXIES replaces the private ranges: %s", got)
	}
}
