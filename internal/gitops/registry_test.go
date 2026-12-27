package gitops

import (
	"bytes"
	"strings"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/registry"
)

func TestRegistryTenantBoundary(t *testing.T) {
	for _, tc := range []struct {
		image        string
		local, valid bool
	}{
		{"git.lab.test/acme/shop:v1", true, true},
		{"git.lab.test/acme/shop@sha256:" + strings.Repeat("a", 64), true, true},
		{"docker.io/example/shop:v1", false, true},
		{"git.lab.test/other/shop:v1", false, false},
		{"git.lab.test/acme2/shop:v1", false, false},
		{"git.lab.test/acme/../other/shop:v1", false, false},
		{"git.lab.test./acme/shop:v1", false, false},
	} {
		out, err := resources("lab.test", "acme", "deployments", "shop", []byte("image: "+tc.image+"\nreplicas: 1\nport: 8080"))
		if (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.image, err)
			continue
		}
		if err != nil {
			continue
		}
		pod := out[0]["spec"].(M)["template"].(M)["spec"].(M)
		secrets, ok := pod["imagePullSecrets"].([]M)
		if ok != tc.local || ok && (len(secrets) != 1 || secrets[0]["name"] != registry.PullSecret) {
			t.Error(tc.image, secrets)
		}
		if tc.local && pod["containers"].([]M)[0]["imagePullPolicy"] != "Always" {
			t.Error(tc.image)
		}
	}
}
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
