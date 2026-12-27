package observability

import (
	"slices"
	"testing"
)

func TestSharedMetricsRoutes(t *testing.T) {
	for _, tenant := range []string{"demo", "acme", "qlab"} {
		src := MetricsSource(tenant)
		if src["uid"] != "qlab-metrics" {
			t.Fatal("dashboard source changed")
		}
		if tenant == "qlab" {
			if src["url"] != "http://prom-qlab:9090" || src["secureJsonData"] != nil {
				t.Fatal("platform needs cluster metrics")
			}
			continue
		}
		if src["url"] != "http://prom-qlab:8080" || src["jsonData"].(M)["httpHeaderName1"] != TenantHeader || src["secureJsonData"].(M)["httpHeaderValue1"] != tenant {
			t.Fatalf("incorrect scope for %s", tenant)
		}
	}
	args := metricsProxy()["args"].([]string)
	for _, arg := range []string{"-label=tenant", "-header-name=" + TenantHeader, "-error-on-replace", "-enable-label-apis"} {
		if !slices.Contains(args, arg) {
			t.Errorf("missing %s", arg)
		}
	}
}
