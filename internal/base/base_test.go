package base

import (
	"os"
	"testing"
)

func fixture(t *testing.T) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	for _, p := range []string{"etc", "var", "var/lib", "var/log"} {
		if err := r.Mkdir(p, 0755); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestConvergence(t *testing.T) {
	r := fixture(t)
	reconcile := func(n int) {
		t.Helper()
		c, err := Plan(r)
		if err != nil || len(c) != n {
			t.Fatalf("expected %d, got %v %v", n, c, err)
		}
		if err := Apply(r, c); err != nil {
			t.Fatal(err)
		}
	}
	reconcile(4)
	reconcile(0)
	const custom = "{\"custom\": true}"
	if err := r.WriteFile(config, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Chmod(config, 0600); err != nil {
		t.Fatal(err)
	}
	reconcile(1)
	reconcile(0)
	if b, err := r.ReadFile(config); err != nil || string(b) != custom {
		t.Fatal(string(b), err)
	}
}

func TestConflict(t *testing.T) {
	r := fixture(t)
	if err := r.Symlink("../lib", "var/log/qlab"); err != nil {
		t.Fatal(err)
	}
	if _, err := Plan(r); err == nil {
		t.Fatal("accepted symlink")
	}
	if _, err := r.Stat("etc/qlab"); !os.IsNotExist(err) {
		t.Fatal("plan modified filesystem")
	}
}
