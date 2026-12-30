package registry

import (
	"bytes"
	"testing"
)

func TestRegistryHost(t *testing.T) {
	start := []byte("127.0.0.1 localhost\n# do not change\n")
	first, err := hostsEntry(start, "git.lab.test", "10.43.0.5")
	if err != nil || !bytes.HasPrefix(first, start) {
		t.Fatal(err)
	}
	again, err := hostsEntry(first, "git.lab.test", "10.43.0.5")
	if err != nil || !bytes.Equal(again, first) {
		t.Fatal(err)
	}
	moved, err := hostsEntry(first, "git.lab.test", "10.43.0.7")
	if err != nil || bytes.Contains(moved, []byte("10.43.0.5")) {
		t.Fatal(err)
	}
	if _, err = hostsEntry([]byte("10.0.0.1 git.lab.test\n"), "git.lab.test", "10.43.0.1"); err == nil {
		t.Fatal("unmanaged record overwritten")
	}
}
