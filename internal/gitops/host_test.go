package gitops

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/networking"
	"github.com/qlab-platform/qlab-core/internal/observability"
)

func TestSystemIngress(t *testing.T) {
	for _, ns := range []string{"qlab-auth", "qlab-git", "qlab-infra", "qlab-system"} {
		spec := networking.SystemIngress(ns)["spec"].(M)
		peers := spec["ingress"].([]M)[0]["from"].([]M)
		if len(peers) == 0 {
			t.Fatal(ns)
		}
		for _, peer := range peers {
			n := peer["namespaceSelector"].(M)["matchLabels"].(M)["kubernetes.io/metadata.name"].(string)
			if n == "" || strings.HasPrefix(n, "tenant-") || n == "qlab-ci" || n == "kube-system" && peer["podSelector"] == nil {
				t.Fatal(peer)
			}
		}
	}
}
func TestHostDashboardScope(t *testing.T) {
	b, _ := json.Marshal(observability.HostDashboard())
	if !strings.Contains(string(b), "qlab_host_temperature_celsius") {
		t.Fatal("missing host metrics")
	}
	for _, private := range []bool{false, true} {
		b, _ = json.Marshal(observability.Overview("acme", private))
		if strings.Contains(string(b), "qlab_host_") {
			t.Fatal("host data in tenant dashboard")
		}
	}
}
