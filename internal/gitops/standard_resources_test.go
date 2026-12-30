package gitops

import (
	"bytes"
	"encoding/json"
	"testing"

	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"

	"github.com/qlab-platform/qlab-core/internal/observability/grafana"
	"github.com/qlab-platform/qlab-core/internal/observability/logging"
	"github.com/qlab-platform/qlab-core/internal/observability/prometheus"
)

type schemaCheck struct{ t *testing.T }

func (c schemaCheck) Apply(obj any) error {
	m := obj.(M)
	var model any
	switch m["kind"] {
	case "Deployment":
		model = &apps.Deployment{}
	case "Secret":
		model = &corev1.Secret{}
	case "ConfigMap":
		model = &corev1.ConfigMap{}
	case "Service":
		model = &corev1.Service{}
	case "PersistentVolumeClaim":
		model = &corev1.PersistentVolumeClaim{}
	case "NetworkPolicy":
		model = &netv1.NetworkPolicy{}
	case "Ingress":
		model = &netv1.Ingress{}
	default:
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(model); err != nil {
		c.t.Errorf("%s: %v", m["kind"], err)
	}
	return nil
}
func TestMonitoringKubernetesTypes(t *testing.T) {
	c := schemaCheck{t}
	for _, obj := range append(logging.LogResources([]string{"demo"}), grafana.GrafanaResources("test", "lab.test", nil, nil, nil, nil)...) {
		if err := c.Apply(obj); err != nil {
			t.Fatal(err)
		}
	}
	if err := prometheus.InstallProm(c, "test", []string{"demo"}, nil, "qlab-telegram"); err != nil {
		t.Fatal(err)
	}
}

type captureMonitoring []any

func (c *captureMonitoring) Apply(m any) error { *c = append(*c, m); return nil }
func TestMonitoringSnapshot(t *testing.T) {
	var c captureMonitoring
	if err := prometheus.InstallProm(&c, "fixture", []string{"demo", "acme"}, nil, "qlab-telegram"); err != nil {
		t.Fatal(err)
	}
	for _, o := range grafana.GrafanaResources("fixture", "lab.test", nil, nil, nil, nil) {
		c.Apply(o)
	}
	checkManifest(t, "monitoring", c)
}
