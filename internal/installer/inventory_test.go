package installer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

func TestInventoryOwnership(t *testing.T) {
	managedBy := "qlab-gitops"
	tag := ""
	deleted := false
	patched := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/namespaces/qlab-self/services/demo" {
			t.Error(r.URL.Path)
		}
		switch r.Method {
		case "PATCH":
			var m M
			if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
				t.Error(err)
			}
			meta := m["metadata"].(M)
			if meta["uid"] != "a" || meta["labels"].(M)[ownerKey] != ownerValue {
				t.Error("wrong identity")
			}
			patched = true
			tag = ownerValue
		case "DELETE":
			var m M
			if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
				t.Error(err)
			}
			pre := m["preconditions"].(M)
			if pre["uid"] != "a" || pre["resourceVersion"] != "42" {
				t.Error("unconditional delete")
			}
			deleted = true
		}
		json.NewEncoder(w).Encode(M{"kind": "Service", "apiVersion": "v1", "metadata": M{"name": "demo", "uid": "a", "resourceVersion": "42", "labels": M{ownerKey: tag}, "managedFields": []M{{"manager": managedBy, "operation": "Apply"}}}})
	}))
	defer server.Close()
	client, err := dynamic.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	inv := &Session{client: client, current: map[string]types.UID{}}
	obj := M{"apiVersion": "v1", "kind": "Service", "metadata": M{"name": "demo", "namespace": selfNS}, "spec": M{}}
	managedBy = "someone-else"
	if inv.Apply(obj) == nil || patched {
		t.Fatal("adopted foreign service")
	}
	managedBy = "qlab-gitops"
	if err = inv.Apply(obj); err != nil {
		t.Fatal(err)
	}
	if !patched || inv.current["Service/demo"] != "a" || obj["metadata"].(M)["uid"] != nil {
		t.Fatal("legacy registration")
	}
	if inv.prune("Service/demo", "other") == nil || deleted {
		t.Fatal("deleted replacement")
	}
	tag = ""
	if inv.prune("Service/demo", "a") == nil || deleted {
		t.Fatal("deleted unmarked resource")
	}
	for _, kind := range []string{"Secret", "PersistentVolumeClaim", "ConfigMap", "Namespace", "ClusterRole"} {
		if inv.prune(kind+"/demo", "a") == nil || deleted {
			t.Fatal(kind)
		}
	}
	tag = ownerValue
	if err = inv.prune("Service/demo", "a"); err != nil || !deleted {
		t.Fatal(err)
	}
}
