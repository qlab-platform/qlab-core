package gitops

import (
	"errors"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/gateway"
	"github.com/qlab-platform/qlab-core/internal/observability/grafana"
)

type policyCapture struct{ policy any }

var captured = errors.New("captured policy")

func (c *policyCapture) Apply(resource any) error { c.policy = resource; return captured }
func TestServicePolicies(t *testing.T) {
	c := &policyCapture{}
	err := gateway.DeployPeer(c, "test", "lab.test", "qlab-edge-demo", "demo", gateway.Node{Endpoint: "192.0.2.1"}, nil)
	if !errors.Is(err, captured) {
		t.Fatal(err)
	}
	var grafanaPolicy M
	for _, m := range grafana.GrafanaResources("test", "lab.test", nil, nil, nil, nil) {
		if m["kind"] == "NetworkPolicy" {
			grafanaPolicy = m
		}
	}
	if grafanaPolicy == nil {
		t.Fatal("missing Grafana network policy")
	}
	checkManifest(t, "service-policies", []any{c.policy, grafanaPolicy})
}
