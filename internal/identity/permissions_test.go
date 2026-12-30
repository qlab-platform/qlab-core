package identity

import "testing"

func TestTenantPermissions(t *testing.T) {
	d := Directory{Users: map[string]User{"alice": {Groups: []string{"demo", "other-admins"}}}}
	read := func(slug string) ([]byte, error) {
		if slug != "demo/access" {
			t.Fatalf("unexpected lookup %s", slug)
		}
		return []byte("users: {alice: {roles: [deployments, grafana-admin]}}"), nil
	}
	for _, tc := range []struct {
		tenant, role string
		want         bool
	}{
		{"demo", "deployments", true}, {"demo", "access", false}, {"other", "access", true}, {"other", "deployments", false}, {"demo", "grafana-admin", false}, {"demo", "envs", false},
	} {
		ok, err := d.CanReview("alice", tc.tenant, tc.role, read)
		if err != nil || ok != tc.want {
			t.Fatal(tc, err)
		}
	}
	raw, _ := read("demo/access")
	grants, err := ParseGrants(raw)
	if err != nil || !d.Can("alice", "demo", "grafana-admin", grants) {
		t.Fatal(err)
	}
	d.Users["alice"] = User{Groups: []string{"demo"}, Disabled: true}
	if d.Can("alice", "demo", "grafana-admin", grants) {
		t.Fatal("disabled user retained role")
	}
}

func TestMonitoringRoles(t *testing.T) {
	d := Directory{Users: map[string]User{"alice": {Groups: []string{"demo"}}}}
	grants, err := ParseGrants([]byte("users: {alice: {roles: [grafana-read]}}"))
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Monitoring("alice", "demo", grants); got != (MonitoringAccess{Overview: true, Private: true}) {
		t.Fatal(got)
	}
	if got := d.Monitoring("alice", "other", grants); got != (MonitoringAccess{Overview: true}) {
		t.Fatal(got)
	}
	for _, user := range []string{"alice", "missing"} {
		if got := d.Monitoring(user, "qlab", grants); got != (MonitoringAccess{}) {
			t.Fatal(got)
		}
	}
}
