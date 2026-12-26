package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationResume(t *testing.T) {
	dir := t.TempDir()
	var first, second int
	steps := []migration{
		{1, "first", func() error { first++; return nil }},
		{2, "second", func() error {
			second++
			if second == 1 {
				return errors.New("stop")
			}
			return nil
		}},
	}
	if migrate(dir, steps) == nil {
		t.Fatal("failure ignored")
	}
	for range 2 {
		if err := migrate(dir, steps); err != nil {
			t.Fatal(err)
		}
	}
	if first != 1 || second != 2 {
		t.Fatalf("runs: %d %d", first, second)
	}
	if migrate(dir, steps[:1]) == nil {
		t.Fatal("schema downgrade")
	}
	if migrate(t.TempDir(), steps[1:]) == nil {
		t.Fatal("gap accepted")
	}
}

type failedReader struct{}

func (failedReader) Read([]byte) (int, error) { return 0, errors.New("read error") }
func TestAtomicRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qlab")
	if err := publish(path, strings.NewReader("old"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := publish(path, failedReader{}, 0755); err == nil {
		t.Fatal("read error ignored")
	}
	if err := copyExecutable(path, path+".previous"); err != nil {
		t.Fatal(err)
	}
	if err := publish(path, strings.NewReader("new"), 0755); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{path: "new", path + ".previous": "old"} {
		b, err := os.ReadFile(f)
		if err != nil || string(b) != want {
			t.Fatal(f, err)
		}
	}
}

func TestRejectInvalidCandidate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "qlab")
	if err := os.WriteFile(p, []byte("not an executable"), 0600); err != nil {
		t.Fatal(err)
	}
	if validateCandidate(p, "amd64") == nil {
		t.Fatal("invalid binary accepted")
	}
	if validateCandidate("/bin/true", "amd64") == nil {
		t.Fatal("unrelated binary accepted")
	}
}
func TestBuiltCandidate(t *testing.T) {
	path := os.Getenv("QLAB_TEST_BINARY")
	if path == "" {
		t.Skip("set QLAB_TEST_BINARY to a Linux QLab build")
	}
	arch := os.Getenv("QLAB_TEST_ARCH")
	if err := validateCandidate(path, arch); err != nil {
		t.Fatal(err)
	}
	if validateCandidate(path, "wrong") == nil {
		t.Fatal("architecture mismatch accepted")
	}
}
