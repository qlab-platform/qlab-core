package gitops

import (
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
		secrets, ok := pod["imagePullSecrets"].([]any)
		if ok != tc.local || ok && (len(secrets) != 1 || secrets[0].(M)["name"] != registry.PullSecret) {
			t.Error(tc.image, secrets)
		}
		if tc.local && pod["containers"].([]any)[0].(M)["imagePullPolicy"] != "Always" {
			t.Error(tc.image)
		}
	}
}
