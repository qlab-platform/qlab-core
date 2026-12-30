package gitops

import (
	"testing"
)

func TestWorkerIsolation(t *testing.T) {
	editor := map[string][]byte{"env.key": []byte("tls"), "env-web": []byte("writer"), "age-acme": []byte("age"), "owner": []byte("admin")}
	for _, name := range []string{secretWorker, accessWorker} {
		data := workerCredentials(name, editor, "reader")
		if data["env.key"] != nil || data["owner"] != nil || data["age-acme"] == nil {
			t.Fatal("unexpected credentials", name)
		}
		if (data["env-web"] != nil) != (name == accessWorker) || (data["reader"] != nil) != (name == secretWorker) {
			t.Fatal("wrong forgejo token", name)
		}
		dep := workerDeployment(name, "test", data)
		spec := dep["spec"].(M)
		pod := spec["template"].(M)["spec"].(M)
		if dep["metadata"].(M)["namespace"] != "qlab-self" || spec["strategy"].(M)["type"] != "Recreate" || pod["serviceAccountName"] != name || pod["automountServiceAccountToken"] != (name == secretWorker) {
			t.Fatal("wrong worker spec", name)
		}
		for _, v := range pod["volumes"].([]M) {
			if v["hostPath"] != nil {
				t.Fatal("unexpected host mount")
			}
		}
	}
	for _, r := range secretRoles("demo") {
		if r["metadata"].(M)["namespace"] != "tenant-demo" {
			t.Fatal("unexpected RBAC scope")
		}
	}
}
