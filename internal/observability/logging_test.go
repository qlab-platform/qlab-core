package observability

import (
	"strings"
	"testing"
)

func TestSharedLogs(t *testing.T) {
	counts := map[string]int{}
	roles := map[string]bool{}
	for _, obj := range LogResources([]string{"acme", "demo"}) {
		kind := obj["kind"].(string)
		counts[kind]++
		ns := obj["metadata"].(M)["namespace"].(string)
		switch kind {
		case "RoleBinding":
			roles[ns] = true
		case "Role":
		case "ConfigMap":
			files := obj["data"].(M)
			cfg := files["pods.alloy"].(string)
			for _, part := range []string{`names = ["qlab-self","tenant-acme","tenant-demo"]`, `label = "namespace"`, "stage.tenant", "loki.process.format.receiver"} {
				if !strings.Contains(cfg, part) {
					t.Errorf("missing %s", part)
				}
			}
			if strings.Contains(cfg, "stage.json") || !strings.Contains(files["loki.yaml"].(string), "auth_enabled: true") {
				t.Fatal("expected raw tenant logs")
			}
		case "Deployment":
			pod := obj["spec"].(M)["template"].(M)["spec"].(M)
			if pod["automountServiceAccountToken"] != false || len(pod["containers"].([]M)) != 2 {
				t.Fatal("expected two containers with scoped credentials")
			}
		default:
			if ns != selfNS {
				t.Errorf("%s in %s", kind, ns)
			}
		}
	}
	for _, kind := range []string{"Deployment", "Service", "PersistentVolumeClaim", "ConfigMap"} {
		if counts[kind] != 1 {
			t.Errorf("expected one %s", kind)
		}
	}
	for id, ns := range map[string]string{"acme": "tenant-acme", "demo": "tenant-demo", "qlab": "qlab-self"} {
		source := LogSource(id)
		if !roles[ns] || source["secureJsonData"].(M)["httpHeaderValue1"] != ns || source["jsonData"].(M)["httpHeaderName1"] != "X-Scope-OrgID" {
			t.Errorf("incorrect tenant mapping for %s", id)
		}
	}
}
