package manifests

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
)

type M = map[string]any

const SelfNS = "qlab-self"

type Applier interface{ Apply(any) error }

func Object(api, kind, namespace, name string, spec M) M {
	return M{"apiVersion": api, "kind": kind, "metadata": M{"name": name, "namespace": namespace}, "spec": spec}
}

func Meta(name string) M { return M{"namespace": SelfNS, "name": name} }
func PVC(name string) M {
	class := "local-path"
	spec := core.PersistentVolumeClaimSpec{StorageClassName: &class, AccessModes: []core.PersistentVolumeAccessMode{core.ReadWriteOnce}, Resources: core.VolumeResourceRequirements{Requests: core.ResourceList{core.ResourceStorage: resource.MustParse("1Gi")}}}
	return M{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": Meta(name), "spec": spec}
}

func ServicePort(name string, port int32) core.ServicePort {
	return core.ServicePort{Name: name, Port: port, TargetPort: intstr.FromInt32(port)}
}
func Service(name string, port int32, additional ...core.ServicePort) M {
	spec := core.ServiceSpec{Selector: map[string]string{"app": name}, Ports: append([]core.ServicePort{ServicePort("http", port)}, additional...)}
	return M{"apiVersion": "v1", "kind": "Service", "metadata": Meta(name), "spec": spec}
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
