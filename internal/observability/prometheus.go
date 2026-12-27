package observability

import (
	_ "embed"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
)

type M = map[string]any

const selfNS = manifests.SelfNS

//go:embed security_rules.yml
var securityRules string

const grafana = "grafana"

func metricsRole(name, namespace string) []M {
	const group = "rbac.authorization.k8s.io"
	rules := []M{{"apiGroups": []string{""}, "resources": []string{"pods"}, "verbs": []string{"list"}}, {"apiGroups": []string{"metrics.k8s.io"}, "resources": []string{"pods"}, "verbs": []string{"list"}}, {"apiGroups": []string{"apps"}, "resources": []string{"deployments"}, "verbs": []string{"list"}}}
	prefix := ""
	meta := M{"name": name, "namespace": namespace}
	if namespace == "" {
		prefix = "Cluster"
		meta = M{"name": "qlab-node-metrics"}
		rules = []M{{"apiGroups": []string{"", "metrics.k8s.io"}, "resources": []string{"nodes"}, "verbs": []string{"list"}}}
	}
	return []M{
		{"apiVersion": group + "/v1", "kind": prefix + "Role", "metadata": meta, "rules": rules},
		{"apiVersion": group + "/v1", "kind": prefix + "RoleBinding", "metadata": meta, "roleRef": M{"apiGroup": group, "kind": prefix + "Role", "name": meta["name"]}, "subjects": []M{{"kind": "ServiceAccount", "name": name, "namespace": selfNS}}},
	}
}
func InstallProm(resources manifests.Applier, image string, tenants, edges []string, notifyName string) error {
	const name = "prom-qlab"
	if err := manifests.ApplyAll(resources, M{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": manifests.Meta(name), "automountServiceAccountToken": false}); err != nil {
		return err
	}
	targets := []string{"", selfNS}
	for _, id := range tenants {
		targets = append(targets, "tenant-"+id)
	}
	for _, ns := range targets {
		if err := manifests.ApplyAll(resources, metricsRole(name, ns)...); err != nil {
			return err
		}
	}
	cfg := "global:\n  scrape_interval: 30s\n  scrape_timeout: 10s\nscrape_configs:\n- job_name: kubernetes\n  static_configs:\n  - targets: ['127.0.0.1:9102']\n"
	cfg += appScrape
	secretPath := "/var/run/secrets/kubernetes.io/serviceaccount"
	volumes := []M{
		{"name": "config", "configMap": M{"name": name}},
		{"name": "data", "persistentVolumeClaim": M{"claimName": name}},
		{"name": "token", "projected": M{"sources": []M{{"serviceAccountToken": M{"path": "token", "expirationSeconds": 3600}}, {"configMap": M{"name": "kube-root-ca.crt", "items": []M{{"key": "ca.crt", "path": "ca.crt"}}}}}}},
	}
	exporter := M{"name": "collector", "image": image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", "tenant-metrics", "qlab"}, "securityContext": manifests.Hardened(), "resources": manifests.Resources("192Mi"), "volumeMounts": []M{{"name": "token", "mountPath": secretPath, "readOnly": true}}}

	volumes = append(volumes, M{"name": "host-stats", "configMap": M{"name": "qlab-host", "optional": true}})
	exporter["volumeMounts"] = append(exporter["volumeMounts"].([]M), M{"name": "host-stats", "mountPath": "/run/qlab-host", "readOnly": true})
	exporter["env"] = []M{{"name": "QLAB_TENANTS", "value": strings.Join(tenants, " ")}}
	prom := M{"name": "prometheus", "image": "docker.io/prom/prometheus:v3.17.0", "imagePullPolicy": "IfNotPresent", "securityContext": manifests.Hardened(), "resources": manifests.Resources("384Mi"),
		"args":           []string{"--config.file=/config/prometheus.yml", "--storage.tsdb.path=/prometheus", "--storage.tsdb.retention.time=7d", "--storage.tsdb.retention.size=512MB", "--query.max-concurrency=4"},
		"volumeMounts":   []M{{"name": "config", "mountPath": "/config", "readOnly": true}, {"name": "data", "mountPath": "/prometheus"}},
		"readinessProbe": M{"httpGet": M{"path": "/-/ready", "port": 9090}, "periodSeconds": 4}}
	policy := manifests.Object("cilium.io/v2", "CiliumNetworkPolicy", selfNS, name, M{
		"endpointSelector": M{"matchLabels": M{"app": name}},
		"ingress":          []M{{"fromEndpoints": []M{{"matchLabels": M{"app": grafana}}}, "toPorts": []M{{"ports": []M{{"port": "9090", "protocol": "TCP"}}}}}},
		"egress":           []M{{"toEntities": []string{"kube-apiserver", "host"}, "toPorts": []M{{"ports": []M{{"port": "6443", "protocol": "TCP"}}}}}},
	})

	policy["spec"].(M)["ingress"].([]M)[0]["fromEndpoints"] = []M{{"matchLabels": M{"app": grafana}}, {"matchLabels": M{"app": notifyName}}}
	for i, edgeName := range edges {
		ip, err := kubecli.Run(nil, "-n", selfNS, "get", "svc", edgeName, "-o", "jsonpath={.spec.clusterIP}")
		if err != nil {
			return err
		}
		if i == 0 {
			cfg += "- job_name: gateway\n  static_configs:\n"
		}
		cfg += "  - targets: ['" + string(ip) + ":9103']\n"
		spec := policy["spec"].(M)
		spec["egress"] = append(spec["egress"].([]M), M{"toEndpoints": []M{{"matchLabels": M{"app": edgeName}}}, "toPorts": []M{{"ports": []M{{"port": "9103", "protocol": "TCP"}}}}})
	}
	files := M{"prometheus.yml": cfg + "rule_files: ['/config/alerts.yml']\n", "alerts.yml": securityRules}
	spec := policy["spec"].(M)
	for _, t := range tenants {
		spec["egress"] = append(spec["egress"].([]M), AppMetricsEgress(t))
	}
	spec["ingress"] = append(spec["ingress"].([]M), proxyIngress())
	service := manifests.Service(name, 9090)
	service["spec"].(M)["ports"] = append(service["spec"].(M)["ports"].([]M), proxyPort())
	return manifests.ApplyAll(resources, policy, manifests.PVC(name), service, M{"apiVersion": "v1", "kind": "ConfigMap", "metadata": manifests.Meta(name), "data": files}, manifests.Deployment(name, 65534, []M{prom, exporter, metricsProxy()}, volumes, M{"serviceAccountName": name}, files))
}
