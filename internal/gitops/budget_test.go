package gitops

import (
	"os"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/tenants"
)

func TestTenantBudgets(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir+"/resources/acme", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/resources/acme/budgets.yaml", []byte("cpu: 0.75\nmemory: 512Mi"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for tenant, want := range map[string]tenants.Capacity{"acme": {CPU: "750m", Memory: "512Mi"}, "other": {CPU: "0", Memory: "0"}} {
		q, err := readBudget(root, tenant)
		if err != nil {
			t.Fatal(err)
		}
		hard := q["spec"].(M)["hard"].(M)
		for _, key := range []string{"requests.", "limits."} {
			if hard[key+"cpu"] != want.CPU || hard[key+"memory"] != want.Memory || q["metadata"].(M)["namespace"] != "tenant-"+tenant {
				t.Fatal(q)
			}
		}
	}
	for _, raw := range []string{"", "cpu: 500m", "cpu: 2000Mi\nmemory: 1Gi", "cpu: 2\nmemory: 2048Mb", "cpu: 0\nmemory: 1Gi", "cpu: 0.0001\nmemory: 512Mi", "cpu: 1\nmemory: 0Mi", "cpu: 1\nmemory: 1Gi\nnamespace: other"} {
		if _, err := tenants.ComputeQuota("acme", []byte(raw)); err == nil {
			t.Error(raw)
		}
	}
}
func TestWorkloadLimits(t *testing.T) {
	for kind, input := range map[string]string{"resources": "storageGi: 2\n", "deployments": "image: docker.io/test/app:1\nport: 80\nreplicas: 2\n"} {
		for _, r := range []string{"requests: {cpu: 1, memory: 256Mi}", "requests: {cpu: 10m, memory: 1Gi}", "limits: {cpu: 20m}", "gpu: 1"} {
			if _, err := resources("qlab.test", "acme", kind, "x", []byte(input+"resources:\n  "+r)); err == nil {
				t.Error(kind, r)
			}
		}
		result, err := resources("qlab.test", "acme", kind, "x", []byte(input+"resources:\n  limits: {cpu: 10m, memory: 128Mi}"))
		if err != nil {
			t.Fatal(err)
		}
		spec := result[0]["spec"].(M)
		if kind == "deployments" {
			spec = spec["template"].(M)["spec"].(M)["containers"].([]any)[0].(M)
		}
		res := spec["resources"].(M)
		if res["requests"].(M)["cpu"] != "10m" || res["limits"].(M)["memory"] != "128Mi" {
			t.Fatal(spec)
		}
	}
}
