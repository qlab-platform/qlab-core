package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/environments"

	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/observability"
)

func checkManifest(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := "testdata/" + name + ".json"
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Normalize field order for typed Kubernetes structs.
	var normalized any
	decoder := json.NewDecoder(bytes.NewReader(got))
	decoder.UseNumber()
	if err = decoder.Decode(&normalized); err != nil {
		t.Fatal(err)
	}
	got, err = json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace(want), got) {
		t.Errorf("unexpected manifest change in %s", path)
	}
}
func TestManifestContracts(t *testing.T) {
	for _, tc := range []struct{ name, kind, data string }{
		{"legacy", "deployments", "image: example.com/shop:1\nport: 8080\nreplicas: 1"},
		{"probes", "deployments", "image: example.com/shop:1\nport: 8080\nreplicas: 2\nmetrics: {port: 9091}\nhealth: {}\nready: {}\nstartup: {}"},
		{"network", "network", examplePolicy},
	} {
		items, err := resources("qlab.test", "acme", tc.kind, "accounting", []byte(tc.data))
		if err != nil {
			t.Fatal(err)
		}
		checkManifest(t, tc.name, items)
	}
	checkManifest(t, "logs", observability.LogResources([]string{"acme", "demo"}))
	checkManifest(t, "datasources", []M{observability.MetricsSource("qlab"), observability.MetricsSource("demo"), observability.LogSource("qlab"), observability.LogSource("demo")})
	checkManifest(t, "policies", []any{environments.EditorPolicy("envs"), observability.AppMetricsIngress(), observability.AppMetricsEgress("demo"), observability.MetricsEgress(), observability.LogEgress()})
}
