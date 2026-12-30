package gitops

import (
	"slices"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
	"github.com/qlab-platform/qlab-core/internal/identity"
	"github.com/qlab-platform/qlab-core/internal/workloads/publication"
)

func TestGatewayDomains(t *testing.T) {
	for _, z := range []string{"", "com", "co.uk", "test", "example.test", "example.ru", "api.tenant.net", "127.0.0.1", "*.site.com", "-a.com"} {
		if publication.ValidZone(z, "lab.example.ru") {
			t.Errorf("accepted %q", z)
		}
	}
	if !publication.ValidZone("tenant.co.uk", "example.ru") {
		t.Fatal("valid registrable domain rejected")
	}
	for _, cfg := range []string{
		"visibility: private\ndomains: [api.site.com]",
		"visibility: public\ndomains: [git.example.ru]",
		"visibility: public\ndomains: [example.com, example.com]",
		"visibility: public\ndomains: [127.0.0.1]",
		"defaultDomain: false",
		"gateways: []",
		"gateways: [ru-1, ru-1]",
	} {
		if _, err := publication.Render("example.ru", "acme", "shop", []byte("application: hello\n"+cfg)); err == nil {
			t.Errorf("accepted %q", cfg)
		}
	}
	if _, err := publication.Render("example.ru", "acme", "shop", []byte("application: hello\nvisibility: public\ndomains: [api.site.com]\ngateways: [ru-1]\ndefaultDomain: false")); err != nil {
		t.Fatal(err)
	}
}
func TestGatewayAccess(t *testing.T) {
	if _, err := identity.ParseGrants([]byte("users:\n  alice:\n    roles: [domains]")); err != nil {
		t.Fatal(err)
	}
	before := tree{"domains/site.com.yaml": {SHA: "abc"}}
	after := tree{"routes/api.yaml": {SHA: "xyz"}}
	roles := publicationRoles(before, after)
	if !slices.Contains(roles, "domains") || !slices.Contains(roles, "publications") {
		t.Fatal(roles)
	}
	if roles = publicationRoles(before, tree{}); !slices.Equal(roles, []string{"domains"}) {
		t.Fatal(roles)
	}
	a := edgeStore{Client: forgejo.Client{URL: "https://git.example.ru"}}
	if a.challenge("acme", "site.com") == a.challenge("demo", "site.com") {
		t.Fatal("shared challenge")
	}
}
