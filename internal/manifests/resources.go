package manifests

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

type M = map[string]any

const SelfNS = "qlab-self"

type Applier interface{ Apply(any) error }

func Object(api, kind, namespace, name string, spec M) M {
	return M{"apiVersion": api, "kind": kind, "metadata": M{"name": name, "namespace": namespace}, "spec": spec}
}

func Meta(name string) M { return M{"namespace": SelfNS, "name": name} }
func PVC(name string) M {
	return Object("v1", "PersistentVolumeClaim", SelfNS, name, M{"storageClassName": "local-path", "accessModes": []string{"ReadWriteOnce"}, "resources": M{"requests": M{"storage": "1Gi"}}})
}
func Service(name string, port int) M {
	return Object("v1", "Service", SelfNS, name, M{"selector": M{"app": name}, "ports": []M{{"name": "http", "port": port, "targetPort": port}}})
}
func Hardened() M {
	return M{"allowPrivilegeEscalation": false, "capabilities": M{"drop": []string{"ALL"}}, "readOnlyRootFilesystem": true}
}
func Resources(mem string) M {
	return M{"requests": M{"cpu": "20m", "memory": "48Mi"}, "limits": M{"cpu": "1", "memory": mem}}
}
func Deployment(name string, uid int, containers, volumes []M, extra M, hash any) M {
	labels := M{"app": name}
	pod := M{"containers": containers, "volumes": volumes, "automountServiceAccountToken": false, "enableServiceLinks": false, "securityContext": M{"runAsNonRoot": true, "runAsUser": uid, "runAsGroup": uid, "fsGroup": uid, "seccompProfile": M{"type": "RuntimeDefault"}}}
	for k, v := range extra {
		pod[k] = v
	}
	b, _ := json.Marshal(hash)
	return Object("apps/v1", "Deployment", SelfNS, name, M{"strategy": M{"type": "Recreate"}, "replicas": 1, "revisionHistoryLimit": 1, "selector": M{"matchLabels": labels}, "template": M{"metadata": M{"labels": labels, "annotations": M{"qlab/config": fmt.Sprintf("%x", sha256.Sum256(b))}}, "spec": pod}})
}
func ApplyAll(resources Applier, items ...M) error {
	for _, item := range items {
		if err := resources.Apply(item); err != nil {
			return err
		}
	}
	return nil
}
