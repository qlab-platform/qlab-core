package platform

import (
	"bytes"
	"context"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

func TestChart(t *testing.T) {
	c, err := loader.LoadArchive(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if c.Metadata.Name != "cloudnative-pg" || c.Metadata.Version != "0.30.0" {
		t.Fatal(c.Metadata)
	}
}

func TestNoImplicitPasswordRotation(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientset()
	dyn := dfake.NewSimpleDynamicClient(runtime.NewScheme())
	api := dyn.Resource(clusters).Namespace(infra)
	if needed, err := reconcileDB(ctx, client, api, false); !needed || err != nil {
		t.Fatal(needed, err)
	}
	if len(client.Actions()) != 1 || len(dyn.Actions()) != 1 {
		t.Fatal("plan must only read")
	}
	c := manifest()
	if err := unstructured.SetNestedSlice(c.Object, []any{map[string]any{"type": "Ready", "status": "True"}}, "status", "conditions"); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Create(ctx, c, meta.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcileDB(ctx, client, api, true); err == nil {
		t.Fatal("missing Secret should require recovery")
	}
	s := &v1.Secret{ObjectMeta: meta.ObjectMeta{Name: secret, Namespace: infra}, Type: v1.SecretTypeBasicAuth, Data: map[string][]byte{"username": []byte("qlab"), "password": []byte("test")}}
	if _, err := client.CoreV1().Secrets(infra).Create(ctx, s, meta.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	client.ClearActions()
	dyn.ClearActions()
	for _, apply := range []bool{false, true} {
		if changed, err := reconcileDB(ctx, client, api, apply); err != nil || changed {
			t.Fatal(changed, err)
		}
	}
	for _, a := range append(client.Actions(), dyn.Actions()...) {
		if a.GetVerb() != "get" {
			t.Fatal(a.GetVerb())
		}
	}
}

func TestCiliumChart(t *testing.T) {
	chart, err := loader.LoadArchive(bytes.NewReader(ciliumChart))
	if err != nil {
		t.Fatal(err)
	}
	if chart.Metadata.Name != "cilium" || chart.Metadata.Version != "1.20.6" {
		t.Fatal(chart.Metadata)
	}
}
