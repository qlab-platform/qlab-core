package gitops

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/identity"
)

func TestUsers(t *testing.T) {
	hash := "$argon2id$v=19$m=65536,t=3,p=2$" + base64.RawStdEncoding.EncodeToString(make([]byte, 16)) + "$" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	sample := "users:\n  fad.egor05:\n    displayname: Egor\n    email: egor@example.org\n    password: '" + hash + "'\n    groups: [acme, administrators]\n"
	admin := User{Email: "administrator@qlab.test", Password: "retained"}
	got, err := identity.Merge([]byte(sample), admin)
	if err != nil || len(got.Users) != 2 || got.Users["administrator"].Password != "retained" {
		t.Fatal(err)
	}
	for _, repl := range [][2]string{{"fad.egor05", "administrator"}, {"egor@example.org", admin.Email}, {"administrators", "forgejo-admins"}, {hash, "plaintext"}, {"groups", "typo"}} {
		if _, err := identity.Merge([]byte(strings.ReplaceAll(sample, repl[0], repl[1])), admin); err == nil {
			t.Error(repl[0])
		}
	}
}
func TestTenant(t *testing.T) {
	for _, c := range []struct {
		kind, input string
		want        int
	}{
		{"deployments", "image: docker.io/nginxinc/nginx-unprivileged:1.27-alpine\nport: 8080\nreplicas: 1", 2},
		{"deployments", "image: docker.io/x/app:1\nport: 80\nreplicas: 5", 0},
		{"publications", "application: hello", 1},
		{"publications", "application: hello\nhost: git.qlab.test", 0},
		{"publications", "application: hello.other", 0},
		{"resources", "storageGi: 2", 1},
		{"resources", "storageGi: 30", 0},
		{"resources", "storageGi: 1\nnamespace: qlab-system", 0},
	} {
		out, err := resources("qlab.test", "acme", c.kind, "catalog", []byte(c.input))
		if len(out) != c.want || (err == nil) != (c.want > 0) {
			t.Error(c.kind, err)
		}
		for _, item := range out {
			if item["metadata"].(M)["namespace"] != "tenant-acme" {
				t.Fatal("wrong namespace")
			}
		}
	}
}
