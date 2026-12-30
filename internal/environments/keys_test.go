package environments

import (
	"os"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
)

func TestEnsureKeys(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", t.TempDir())
	files := forgejo.Tree{"secrets/shop.yaml": {}}
	calls := 0
	ensure := func() error {
		return EnsureKeys([]string{"demo"}, func(string) (string, forgejo.Tree, error) { calls++; return "", files, nil })
	}
	if ensure() == nil {
		t.Fatal("replaced lost key")
	}
	if _, err := os.Stat(KeyPath("demo")); !os.IsNotExist(err) {
		t.Fatal("unexpected key file")
	}
	files = nil
	if err := ensure(); err != nil {
		t.Fatal(err)
	}
	first, err := Identity("demo")
	if err != nil {
		t.Fatal(err)
	}
	if err = ensure(); err != nil {
		t.Fatal(err)
	}
	second, err := Identity("demo")
	if err != nil || first.String() != second.String() || calls != 2 {
		t.Fatal("key was not reused")
	}
}
