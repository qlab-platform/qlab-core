package components

import (
	"strings"
	"testing"
)

func TestConfig(t *testing.T) {
	for input, want := range map[string]Config{
		"k3s: true":                     {K3s: true},
		"k3s: true\npostgresql: true":   {K3s: true, PostgreSQL: true},
		"k3s: false\npostgresql: false": {},
	} {
		got, err := decode(strings.NewReader(input))
		if err != nil || got != want {
			t.Errorf("%q: got %v, %v", input, got, err)
		}
	}
	for _, input := range []string{"", "postgresql: true", "doker: true", "k3s: true\nk3s: false", "k3s: 3", "k3s: true\n---\npostgresql: true"} {
		if _, err := decode(strings.NewReader(input)); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestBaseOnly(t *testing.T) {
	list, err := (Config{}).Plan()
	if err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}
