package manifests

import (
	"encoding/json"
	"testing"

	core "k8s.io/api/core/v1"
)

func TestSharedServicePorts(t *testing.T) {
	raw, err := json.Marshal(Service("prom-qlab", 9090, ServicePort("tenant", 8080)))
	if err != nil {
		t.Fatal(err)
	}
	var svc core.Service
	if err = json.Unmarshal(raw, &svc); err != nil {
		t.Fatal(err)
	}
	if svc.Namespace != SelfNS || len(svc.Spec.Ports) != 2 || svc.Spec.Selector["app"] != "prom-qlab" {
		t.Fatal("unexpected service")
	}
	for i, p := range svc.Spec.Ports {
		if p.Name != []string{"http", "tenant"}[i] || p.Port != []int32{9090, 8080}[i] || int(p.Port) != p.TargetPort.IntValue() {
			t.Fatal(p)
		}
	}
}
