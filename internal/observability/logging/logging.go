package logging

import (
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/manifests"
)

//go:embed pod_logs.json
var PodLogsDashboard json.RawMessage

//go:embed loki.yaml
var lokiConfig string

//go:embed pods.alloy
var alloyConfig string

func logNamespace(t string) string {
	if t == "qlab" {
		return selfNS
	}
	return "tenant-" + t
}

func LogResources(tenants []string) []M {
	const name = "qlab-logs"
	const group = "rbac.authorization.k8s.io"
	items := []M{}
	namespaces := []string{}
	for _, t := range append([]string{"qlab"}, tenants...) {
		ns := logNamespace(t)
		namespaces = append(namespaces, ns)
		meta := M{"namespace": ns, "name": name}
		items = append(items,
			M{"apiVersion": group + "/v1", "kind": "Role", "metadata": meta, "rules": []M{
				{"apiGroups": []string{""}, "resources": []string{"pods"}, "verbs": []string{"get", "list", "watch"}},
				{"apiGroups": []string{""}, "resources": []string{"pods/log"}, "verbs": []string{"get"}},
			}},
			M{"apiVersion": group + "/v1", "kind": "RoleBinding", "metadata": meta, "roleRef": M{"apiGroup": group, "kind": "Role", "name": name}, "subjects": []M{{"kind": "ServiceAccount", "name": name, "namespace": selfNS}}},
		)
	}
	raw, _ := json.Marshal(namespaces)
	files := map[string]string{"loki.yaml": lokiConfig, "pods.alloy": strings.ReplaceAll(alloyConfig, "NAMESPACES", string(raw))}
	volumes := []M{
		{"name": "config", "configMap": M{"name": name}},
		{"name": "data", "persistentVolumeClaim": M{"claimName": name}},
		{"name": "token", "projected": M{"sources": []M{
			{"serviceAccountToken": M{"path": "token", "expirationSeconds": 3600}},
			{"configMap": M{"name": "kube-root-ca.crt", "items": []M{{"key": "ca.crt", "path": "ca.crt"}}}},
			{"downwardAPI": M{"items": []M{{"path": "namespace", "fieldRef": M{"fieldPath": "metadata.namespace"}}}}},
		}}},
	}
	config := M{"name": "config", "mountPath": "/config", "readOnly": true}
	loki := M{"name": "loki", "image": "docker.io/grafana/loki:3.7.11", "args": []string{"-config.file=/config/loki.yaml"},
		"securityContext": manifests.Hardened(), "resources": manifests.Resources("512Mi"),
		"volumeMounts":   []M{config, {"name": "data", "mountPath": "/data"}},
		"readinessProbe": M{"httpGet": M{"path": "/ready", "port": 3100}, "periodSeconds": 5}}
	alloy := M{"name": "alloy", "image": "docker.io/grafana/alloy:v1.23.0",
		"args":            []string{"run", "--disable-reporting", "--storage.path=/state", "--server.http.listen-addr=0.0.0.0:12345", "/config/pods.alloy"},
		"securityContext": manifests.Hardened(), "resources": manifests.Resources("256Mi"),
		"volumeMounts":   []M{config, {"name": "data", "mountPath": "/state", "subPath": "alloy"}, {"name": "token", "mountPath": "/var/run/secrets/kubernetes.io/serviceaccount", "readOnly": true}},
		"readinessProbe": M{"httpGet": M{"path": "/-/ready", "port": 12345}, "periodSeconds": 5}}
	alloy["resources"].(M)["requests"].(M)["memory"] = "160Mi"
	loki["resources"].(M)["requests"].(M)["memory"] = "96Mi"
	policy := manifests.Object("cilium.io/v2", "CiliumNetworkPolicy", selfNS, name, M{
		"endpointSelector": M{"matchLabels": M{"app": name}},
		"ingress":          []M{{"fromEndpoints": []M{{"matchLabels": M{"app": grafana}}}, "toPorts": []M{{"ports": []M{{"port": "3100", "protocol": "TCP"}}}}}},
		"egress":           []M{{"toEntities": []string{"kube-apiserver", "host"}, "toPorts": []M{{"ports": []M{{"port": "6443", "protocol": "TCP"}}}}}},
	})
	return append(items,
		M{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": manifests.Meta(name), "automountServiceAccountToken": false},
		policy, manifests.PVC(name), manifests.Service(name, 3100),
		M{"apiVersion": "v1", "kind": "ConfigMap", "metadata": manifests.Meta(name), "data": files},
		manifests.Deployment(name, 10001, []M{loki, alloy}, volumes, M{"serviceAccountName": name}, files))
}

func LogSource(t string) M {
	return M{"uid": "qlab-logs", "name": "Loki", "type": "loki", "url": "http://qlab-logs:3100", "access": "proxy", "isDefault": false,
		"jsonData":       M{"httpHeaderName1": "X-Scope-OrgID"},
		"secureJsonData": M{"httpHeaderValue1": logNamespace(t)}}
}

func LogEgress() manifests.EgressRule { return manifests.To(manifests.LocalApp("qlab-logs"), 3100) }

const selfNS = manifests.SelfNS

type M = manifests.M

const grafana = "grafana"
