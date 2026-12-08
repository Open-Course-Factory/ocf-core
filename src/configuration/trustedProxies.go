package config

import (
	"os"
	"strings"

	"github.com/gin-gonic/gin"
)

// clusterProxies are the private ranges ocf-core's ingress reaches it from
// (the cluster's pod and node networks, a local proxy). A client on the
// internet is never inside them.
var clusterProxies = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "127.0.0.0/8", "::1/128", "fc00::/7"}

// TrustProxies lets only the proxies in front of ocf-core say who the client
// is (X-Forwarded-For), so a visitor cannot pick the address the rate limits
// count. Gin trusts every address by default. TRUSTED_PROXIES, a comma list
// of addresses or ranges, replaces the private ranges.
func TrustProxies(r *gin.Engine) error {
	proxies := clusterProxies
	if listed := os.Getenv("TRUSTED_PROXIES"); listed != "" {
		proxies = strings.Split(listed, ",")
		for i := range proxies {
			proxies[i] = strings.TrimSpace(proxies[i])
		}
	}
	return r.SetTrustedProxies(proxies)
}
