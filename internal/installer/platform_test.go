package installer

import (
	"errors"
	"slices"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/manifests"
)

type testPlatform struct {
	calls  []string
	failAt string
}

func (p *testPlatform) record(name string) error {
	p.calls = append(p.calls, name)
	if name == p.failAt {
		return errors.New("stop")
	}
	return nil
}
func (p *testPlatform) Connect() error { return p.record("connect") }
func (p *testPlatform) Repositories(extra string) ([]string, error) {
	return []string{"demo", extra}, p.record("repositories")
}
func (p *testPlatform) Applications() error        { return p.record("applications") }
func (p *testPlatform) Tenant(name string) error   { return p.record(name) }
func (p *testPlatform) WaitSync(name string) error { return p.record(name) }
func (p *testPlatform) Services(_ manifests.Applier, tenants []string) error {
	if !slices.Equal(tenants, []string{"demo", "acme"}) {
		return errors.New("wrong tenants")
	}
	return p.record("services")
}
func (p *testPlatform) MarkEnabled() error { return p.record("enabled") }

func TestPlatformStopsAtFailure(t *testing.T) {
	want := []string{"connect", "repositories", "applications", "demo", "acme",
		"qlab-deployments-demo", "qlab-publications-demo", "qlab-resources-demo", "qlab-network-demo",
		"qlab-deployments-acme", "qlab-publications-acme", "qlab-resources-acme", "qlab-network-acme",
		"qlab-users", "services", "enabled"}
	for i, name := range want {
		p := &testPlatform{failAt: name}
		if configure(p, "acme", nil) == nil || !slices.Equal(p.calls, want[:i+1]) {
			t.Fatalf("failure at %s: %v", name, p.calls)
		}
	}
	p := &testPlatform{}
	if err := configure(p, "acme", nil); err != nil || !slices.Equal(p.calls, want) {
		t.Fatal(err, p.calls)
	}
}
