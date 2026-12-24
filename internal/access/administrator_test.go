package access

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestAdministrator(t *testing.T) {
	dir := t.TempDir()
	hash, err := initialPassword(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "administrator.password")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != 0600 {
		t.Fatal("password file must be private")
	}
	pw, err := os.ReadFile(path)
	if err != nil || len(pw) < 27 {
		t.Fatal("missing initial password")
	}
	if _, err = initialPassword(dir); err != nil {
		t.Fatal(err)
	}
	next, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(pw, next) {
		t.Fatal("password rotated on retry")
	}
	s := state{Domain: "qlab.test", AdministratorHash: hash}
	for _, input := range []string{"", "users: {demo: {password: test, groups: [developers]}}"} {
		data, err := s.mergeUsers([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, bytes.TrimSpace(pw)) {
			t.Fatal("unhashed password in YAML")
		}
		var result struct {
			Users map[string]struct {
				Password, Email string
				Groups          []string
			}
		}
		if err = yaml.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		admin := result.Users["administrator"]
		if admin.Password != hash || admin.Email != "administrator@qlab.test" || len(admin.Groups) != 1 || admin.Groups[0] != "forgejo-admins" {
			t.Fatal("incorrect administrator")
		}
		if input != "" && result.Users["demo"].Password != "test" {
			t.Fatal("missing regular user")
		}
	}
}

func TestAdminCollisionAndLegacy(t *testing.T) {
	for _, input := range []string{"users: {Administrator: {password: test}}", "users: {other: {email: Administrator@qlab.test}}"} {
		s := state{Domain: "qlab.test", AdministratorHash: "managed"}
		if _, err := s.mergeUsers([]byte(input)); err == nil {
			t.Fatal("expected reserved identity error")
		}
		s.AdministratorHash = ""
		if b, err := s.mergeUsers([]byte(input)); err != nil || string(b) != input {
			t.Fatal("changed legacy users")
		}
	}
}
