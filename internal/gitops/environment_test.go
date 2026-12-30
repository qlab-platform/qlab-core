package gitops

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/qlab-platform/qlab-core/internal/environments"
)

func TestEnvManifest(t *testing.T) {
	d := t.TempDir()
	for _, folder := range []string{"envs", "secrets"} {
		if err := os.Mkdir(filepath.Join(d, folder), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, data string) {
		if err := os.WriteFile(filepath.Join(d, path, "shop.yaml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(d)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	build := func() M {
		items, err := resources("qlab.test", "acme", "deployments", "shop", []byte("image: docker.io/test/app:1\nport: 8000\nreplicas: 1"))
		if err != nil {
			t.Fatal(err)
		}
		if err = environments.Inject(root, "shop", items[0]); err != nil {
			t.Fatal(err)
		}
		return items[0]["spec"].(M)["template"].(M)["spec"].(M)["containers"].([]any)[0].(M)
	}
	if build()["env"].([]M)[0]["value"] != "8000" {
		t.Fatal("missing PORT")
	}
	write("envs", "FEATURE: 'true'\nTEXT: '$(SECRET)'")
	write("secrets", "opaque")
	c := build()
	if c["env"].([]M)[2]["value"] != "$$(SECRET)" {
		t.Fatal("interpolation")
	}
	ref := func(c M) string { return c["envFrom"].([]M)[0]["secretRef"].(M)["name"].(string) }
	write("secrets", "rotated")
	if ref(c) == ref(build()) {
		t.Fatal("rotation must change pod template")
	}
	for _, bad := range []string{"PORT: 90", "a: 1\na: 2", "nested: {a: b}", "sops: 1", "X_unencrypted: secret"} {
		if _, e := environments.Parse([]byte(bad)); e == nil {
			t.Error(bad)
		}
	}
}
func TestSopsIntegration(t *testing.T) {
	if _, err := os.Stat(environments.SopsBin); err != nil {
		t.Skip("requires installed SOPS")
	}
	d := t.TempDir()
	t.Setenv("CREDENTIALS_DIRECTORY", d)
	for _, tenant := range []string{"acme", "demo"} {
		id, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(environments.KeyPath(tenant), []byte(id.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	v := environments.Variables{"TOKEN": "test-only-token", "ABC": "123", "MULTI": "a\nb", "EMPTY": ""}
	b, err := environments.Seal("acme", "shop", v)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(v["TOKEN"])) {
		t.Fatal("plaintext")
	}
	got, err := environments.Unseal("acme", "shop", b)
	if err != nil || !maps.Equal(got, v) {
		t.Fatalf("roundtrip: %v", err)
	}
	for _, pair := range []string{"demo/shop", "acme/other"} {
		tenant, app, _ := strings.Cut(pair, "/")
		if _, e := environments.Unseal(tenant, app, b); e == nil {
			t.Fatal("cross scope")
		}
	}
	if _, err = environments.Unseal("acme", "shop", bytes.Replace(b, []byte("TOKEN:"), []byte("OTHER:"), 1)); err == nil {
		t.Fatal("tampering")
	}
}

func TestDeploymentApprovals(t *testing.T) {
	a := reviewer{}
	old := entry{SHA: "old"}
	changed := entry{SHA: "new"}
	const app = "apps/shop.yaml"
	const secret = "secrets/shop.yaml"
	for _, tc := range []struct {
		before, after tree
		want          string
	}{
		{tree{}, tree{app: changed}, "deployments"},
		{tree{app: old, secret: old}, tree{app: changed, secret: old}, "deployments,envs"},
		{tree{app: old, secret: old}, tree{app: old}, "envs"},
		{tree{app: old, secret: old}, tree{app: changed}, "deployments,envs"},
		{tree{}, tree{"envs/orphan.yaml": changed}, ""},
		{tree{app: old}, tree{app: old, "secrets/../shop.yaml": changed}, ""},
		{tree{app: old}, tree{}, ""},
	} {
		got, err := a.deploymentRoles("acme", tc.before, tc.after)
		if strings.Join(got, ",") != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("want %q got %v %v", tc.want, got, err)
		}
	}
}

func TestEnvironmentUsesNamedAppAndPort(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	app := M{"name": "app", "ports": []any{M{"name": "metrics", "containerPort": int64(9091)}, M{"name": "http", "containerPort": int64(8080)}}}
	sidecar := M{"name": "sidecar"}
	deploy := M{"spec": M{"template": M{"spec": M{"containers": []any{sidecar, app}}}}}
	if err = environments.Inject(root, "shop", deploy); err != nil {
		t.Fatal(err)
	}
	if sidecar["env"] != nil || app["env"].([]M)[0]["value"] != "8080" {
		t.Fatal("incorrect injection target")
	}
	if environments.Inject(root, "shop", M{}) == nil {
		t.Fatal("accepted missing containers")
	}
}
