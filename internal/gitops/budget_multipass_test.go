//go:build multipass

package gitops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/tenants"
	"github.com/qlab-platform/qlab-core/internal/workloads"
)

func TestBudgetMultipass(t *testing.T) {
	vm := os.Getenv("QLAB_VM")
	if vm == "" {
		t.Skip("set QLAB_VM")
	}
	tenant := fmt.Sprintf("budget-%d", time.Now().UnixNano())
	ns := "tenant-" + tenant
	cmd := func(obj M, args ...string) (string, error) {
		c := exec.Command("multipass", append([]string{"exec", vm, "--", "sudo", "k3s", "kubectl", "-n", ns}, args...)...)
		if obj != nil {
			b, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			c.Stdin = bytes.NewReader(b)
		}
		out, err := c.CombinedOutput()
		return string(out), err
	}
	run := func(obj M, args ...string) string {
		t.Helper()
		out, err := cmd(obj, args...)
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return out
	}
	run(nil, "create", "ns", ns)
	defer run(nil, "delete", "ns", ns, "--timeout=3m")
	q, err := tenants.ComputeQuota(tenant, []byte("cpu: 1250m\nmemory: 1056Mi"))
	if err != nil {
		t.Fatal(err)
	}
	run(tenants.DefaultLimits(ns), "create", "-f", "-")
	zero, err := tenants.ComputeQuota(tenant, nil)
	if err != nil {
		t.Fatal(err)
	}
	run(zero, "apply", "--server-side", "-f", "-")
	run(nil, "wait", "--for=jsonpath={.status.hard.pods}=0", "quota/compute", "--timeout=30s")
	for _, obj := range []M{
		manifests.Object("v1", "Pod", ns, "blocked", M{"containers": []M{{"name": "test", "image": "docker.io/nginxinc/nginx-unprivileged:1.27-alpine"}}}),
		manifests.Object("v1", "PersistentVolumeClaim", ns, "blocked", M{"accessModes": []string{"ReadWriteOnce"}, "resources": M{"requests": M{"storage": "1Gi"}}}),
	} {
		out, err := cmd(obj, "create", "-f", "-")
		if err == nil || !strings.Contains(out, "exceeded quota") {
			t.Fatal(out)
		}
		t.Log(out)
	}
	run(q, "apply", "--server-side", "-f", "-")
	run(nil, "wait", `--for=jsonpath={.status.hard.limits\.cpu}=1250m`, "quota/compute", "--timeout=30s")
	deploy := func(kind, name, yaml string) {
		items, err := resources("qlab.test", tenant, kind, name, []byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range items {
			run(o, "create", "-f", "-")
		}
	}
	dbs, err := workloads.DatabaseList(tenant, []byte(`databases:
  - orders:
      storageGi: 1
      requests: {cpu: 100m, memory: 256Mi}
      limits: {cpu: 600m, memory: 512Mi}`))
	if err != nil {
		t.Fatal(err)
	}
	run(dbs[0], "create", "-f", "-")
	run(nil, "wait", "--for=condition=Ready", "cluster.postgresql.cnpg.io/db-orders", "--timeout=4m")
	if out := run(nil, "exec", "db-orders-1", "-c", "postgres", "--", "psql", "-d", "app", "-Atc", "select 42"); strings.TrimSpace(out) != "42" {
		t.Fatal(out)
	}
	deploy("deployments", "shop", `image: docker.io/nginxinc/nginx-unprivileged:1.27-alpine
port: 8080
replicas: 2
resources:
  requests: {cpu: 20m, memory: 32Mi}
  limits: {cpu: 300m, memory: 256Mi}`)
	run(nil, "rollout", "status", "deploy/app-shop", "--timeout=2m")
	t.Log(run(nil, "describe", "quota", "compute"))
	for pod, want := range map[string]string{"deploy/app-shop": "30000 100000 268435456", "db-orders-1": "60000 100000 536870912"} {
		container := "app"
		if pod == "db-orders-1" {
			container = "postgres"
		}
		got := strings.Join(strings.Fields(run(nil, "exec", pod, "-c", container, "--", "cat", "/sys/fs/cgroup/cpu.max", "/sys/fs/cgroup/memory.max")), " ")
		if got != want {
			t.Fatalf("%s expected %s got %s", pod, want, got)
		}
	}
	for _, tc := range []struct{ cpu, mem, field string }{{"51m", "16Mi", "limits.cpu"}, {"10m", "33Mi", "limits.memory"}} {
		r := M{"cpu": tc.cpu, "memory": tc.mem}
		probe := manifests.Object("v1", "Pod", ns, "overflow", M{"containers": []M{{"name": "test", "image": "docker.io/nginxinc/nginx-unprivileged:1.27-alpine", "resources": M{"limits": r, "requests": r}}}})
		out, err := cmd(probe, "create", "-f", "-")
		if err == nil || !strings.Contains(out, "exceeded quota") || !strings.Contains(out, tc.field) {
			t.Fatal(out)
		}
		t.Log(out)
	}
}
