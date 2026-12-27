package gitops

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/workloads"
)

func TestDatabaseList(t *testing.T) {
	data := []byte(`databases:
  - orders:
      storageGi: 5
      requests: {cpu: 100m, memory: 256Mi}
      limits: {cpu: 500m, memory: 512Mi}
  - main:
      storageGi: 10
      limits: {cpu: 1, memory: 1Gi}
`)
	items, err := workloads.DatabaseList("acme", data)
	if err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	for i, key := range []string{"orders", "main"} {
		meta := items[i]["metadata"].(M)
		if meta["name"] != "db-"+key || meta["namespace"] != "tenant-acme" {
			t.Fatal(meta)
		}
	}
	if items[1]["spec"].(M)["resources"].(M)["limits"].(M)["memory"] != "1Gi" {
		t.Fatal(items)
	}
	if out, err := workloads.DatabaseList("acme", []byte("databases: []")); err != nil || len(out) > 0 {
		t.Fatal(err)
	}
	for _, item := range []string{
		"null", "{}", "[{main: {storageGi: 1}, orders: {storageGi: 2}}]",
		"[{main: {storageGi: 1}}, {main: {storageGi: 2}}]",
		"[{main: {storageGi: 5}, limits: {cpu: 500m, memory: 256Mi}}]",
		"[{main: {storageGi: 5, resources: {}}}]",
		"[{bad.name: {storageGi: 1}}]", "[{orders: {storageGi: 11}}]",
		"[{a: {storageGi: 1}}, {b: {storageGi: 1}}, {c: {storageGi: 1}}, {d: {storageGi: 1}}]",
	} {
		if _, err := workloads.DatabaseList("acme", []byte("databases: "+item)); err == nil {
			t.Errorf("accepted %s", item)
		}
	}
}
func TestResourceMigration(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	render := func(name string) []M {
		objects, err := tenantResources(root, name)
		if err != nil {
			t.Fatal(err)
		}
		return objects
	}
	write("requests/acme/catalog.yaml", "storageGi: 2")
	write("budgets/acme.yaml", "cpu: 1\nmemory: 1Gi")
	before := render("acme")
	checkZero := func(q M) {
		for _, key := range []string{"limits.cpu", "requests.memory", "requests.storage", "pods", "persistentvolumeclaims"} {
			if q["spec"].(M)["hard"].(M)[key] != "0" {
				t.Fatal(q)
			}
		}
	}
	checkZero(before[0])
	write("resources/acme/databases.yaml", "databases: [{catalog: {storageGi: 2}}]")
	if _, err = tenantResources(root, "acme"); err == nil {
		t.Fatal("mixed formats allowed")
	}
	if err = os.Remove(dir + "/requests/acme/catalog.yaml"); err != nil {
		t.Fatal(err)
	}
	checkZero(render("acme")[0])
	write("resources/acme/budgets.yaml", "cpu: 2\nmemory: 2Gi\nstorageGi: 15")
	after := render("acme")
	if !reflect.DeepEqual(before[1:], after[1:]) || len(after) != 2 {
		t.Fatal(after)
	}
	if after[0]["spec"].(M)["hard"].(M)["requests.storage"] != "15Gi" {
		t.Fatal(after)
	}
	other := render("other")
	if len(other) != 1 {
		t.Fatal(other)
	}
	checkZero(other[0])
}
