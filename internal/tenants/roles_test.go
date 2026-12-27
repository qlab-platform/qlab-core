package tenants

import (
	"reflect"
	"testing"
)

func TestTenantRoles(t *testing.T) {
	m, err := Roles([]string{"demo", "acme"})
	if err != nil {
		t.Fatal(err)
	}
	for group, want := range map[string]M{"demo": {"demo": []string{"members", "project-readers"}}, "demo-admins": {"demo": []string{"Owners"}}, "administrators": {"qlab": []string{"administrators"}}} {
		if !reflect.DeepEqual(m[group], want) {
			t.Fatalf("%s: %v", group, m[group])
		}
	}
	if _, err = Roles([]string{"demo", "demo-admins"}); err == nil {
		t.Fatal("ambiguous admin role")
	}
}
