package observability

import (
	"testing"

	"github.com/qlab-platform/qlab-core/internal/identity"
)

func TestGrafanaScope(t *testing.T) {
	u := grafUser{Login: "alice", Email: "a@example.com"}
	for _, tc := range []struct {
		org, group, grant, role string
		private                 bool
	}{
		{"acme", "demo", "grafana-admin", "Viewer", false},
		{"acme", "acme", "envs", "Viewer", false},
		{"acme", "acme", "grafana-read", "Viewer", true},
		{"acme", "acme", "grafana-admin", "Editor", true},
		{"qlab", "acme", "grafana-admin", "", false},
		{"qlab", "administrators", "envs", "Viewer", false},
	} {
		g, err := identity.ParseGrants([]byte("users:\n  alice:\n    roles: [" + tc.grant + "]\n"))
		if err != nil {
			t.Fatal(err)
		}
		d := identity.Directory{Users: map[string]identity.User{"alice": {Email: u.Email, Groups: []string{tc.group}}}}
		if role, private := grafanaAccess(u, tc.org, d, g); role != tc.role || private != tc.private {
			t.Errorf("%+v got %q %v", tc, role, private)
		}
		d.Users["alice"] = identity.User{Email: u.Email, Disabled: true, Groups: []string{tc.group}}
		if role, private := grafanaAccess(u, tc.org, d, g); role != "" || private {
			t.Error("disabled account retained access")
		}
	}
}
