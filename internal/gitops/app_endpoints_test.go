package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/observability/discovery"

	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestAppEndpoints(t *testing.T) {
	render := func(extra string) ([]M, error) {
		return resources("qlab.test", "acme", "deployments", "shop", []byte("image: example.com/shop:v1\nport: 8080\nreplicas: 2\n"+extra))
	}
	for _, bad := range []string{"metrics: {}", "metrics: {port: 8080}", "metrics: {port: 65536}", "metrics: {port: 9091, path: '//other'}", "ready: {path: 'http://example.org'}", "health: {port: -1}", "startup: {path: /../foo}", "ready: {host: other}"} {
		if _, err := render(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, enabled := range []bool{false, true} {
		extra := ""
		if enabled {
			extra = "metrics: {port: 9091}\nhealth: {}\nready: {path: /readyz}\nstartup: {port: 9091, path: /health}\n"
		}
		items, err := render(extra)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 2 || len(items[1]["spec"].(M)["ports"].([]any)) != 1 {
			t.Fatal("unexpected exposed ports")
		}
		raw, _ := json.Marshal(items[0]["spec"].(M)["template"])
		var p corev1.Pod
		if err = json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		p.Name = "app-shop-123"
		p.Namespace = "tenant-acme"
		p.Status.Phase = corev1.PodRunning
		p.Status.PodIP = "fd00::1"
		c := p.Spec.Containers[0]
		target, ok := discovery.PodTarget("acme", &p)
		if !enabled {
			if ok || len(c.Ports) != 1 || c.ReadinessProbe != nil || c.LivenessProbe != nil || c.StartupProbe != nil {
				t.Fatal("legacy deployment changed")
			}
			continue
		}
		if c.LivenessProbe.HTTPGet.Path != "/health" || c.LivenessProbe.HTTPGet.Port.IntVal != 8080 || c.ReadinessProbe.HTTPGet.Path != "/readyz" || c.StartupProbe.HTTPGet.Port.IntVal != 9091 || c.StartupProbe.FailureThreshold != 60 {
			t.Fatal("wrong probes")
		}
		if !ok || target.Targets[0] != "[fd00::1]:9091" || target.Labels["tenant"] != "acme" || target.Labels["__metrics_path__"] != "/metrics" {
			t.Fatal(target)
		}
		if _, ok = discovery.PodTarget("demo", &p); ok {
			t.Fatal("wrong namespace")
		}
		p.Status.Phase = corev1.PodSucceeded
		if _, ok = discovery.PodTarget("acme", &p); ok {
			t.Fatal("finished pod")
		}
	}
}
