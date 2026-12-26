package gitops

import "testing"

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
		g, err := parseGrants([]byte("users:\n  alice:\n    roles: [" + tc.grant + "]\n"))
		if err != nil {
			t.Fatal(err)
		}
		d := Directory{Users: map[string]User{"alice": {Email: u.Email, Groups: []string{tc.group}}}}
		if role, private := grafanaAccess(u, tc.org, d, g); role != tc.role || private != tc.private {
			t.Errorf("%+v got %q %v", tc, role, private)
		}
		d.Users["alice"] = User{Email: u.Email, Disabled: true, Groups: []string{tc.group}}
		if role, private := grafanaAccess(u, tc.org, d, g); role != "" || private {
			t.Error("disabled account retained access")
		}
	}
}
