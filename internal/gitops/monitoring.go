package gitops

import (
	"crypto/rand"
	"crypto/sha256"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/state"

	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

//go:embed security_rules.yml
var securityRules string

const grafana = "grafana"

func monMeta(name string) M { return M{"namespace": selfNS, "name": name} }
func monPVC(name string) M {
	return object("v1", "PersistentVolumeClaim", selfNS, name, M{"storageClassName": "local-path", "accessModes": []string{"ReadWriteOnce"}, "resources": M{"requests": M{"storage": "1Gi"}}})
}
func monService(name string, port int) M {
	return object("v1", "Service", selfNS, name, M{"selector": M{"app": name}, "ports": []M{{"name": "http", "port": port, "targetPort": port}}})
}
func hardened() M {
	return M{"allowPrivilegeEscalation": false, "capabilities": M{"drop": []string{"ALL"}}, "readOnlyRootFilesystem": true}
}
func monResources(mem string) M {
	return M{"requests": M{"cpu": "20m", "memory": "48Mi"}, "limits": M{"cpu": "1", "memory": mem}}
}
func monDeploy(name string, uid int, containers, volumes []M, extra M, hash any) M {
	labels := M{"app": name}
	pod := M{"containers": containers, "volumes": volumes, "automountServiceAccountToken": false, "enableServiceLinks": false, "securityContext": M{"runAsNonRoot": true, "runAsUser": uid, "runAsGroup": uid, "fsGroup": uid, "seccompProfile": M{"type": "RuntimeDefault"}}}
	for k, v := range extra {
		pod[k] = v
	}
	b, _ := json.Marshal(hash)
	return object("apps/v1", "Deployment", selfNS, name, M{"strategy": M{"type": "Recreate"}, "replicas": 1, "revisionHistoryLimit": 1, "selector": M{"matchLabels": labels}, "template": M{"metadata": M{"labels": labels, "annotations": M{"qlab/config": fmt.Sprintf("%x", sha256.Sum256(b))}}, "spec": pod}})
}
func monApply(resources applier, items ...M) error {
	for _, item := range items {
		if err := resources.Apply(item); err != nil {
			return err
		}
	}
	return nil
}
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
func installProm(resources applier, image string, tenants []string) error {
	const name = "prom-qlab"
	if err := monApply(resources, M{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": monMeta(name), "automountServiceAccountToken": false}); err != nil {
		return err
	}
	targets := []string{"", selfNS}
	for _, id := range tenants {
		targets = append(targets, "tenant-"+id)
	}
	for _, ns := range targets {
		if err := monApply(resources, metricsRole(name, ns)...); err != nil {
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
	exporter := M{"name": "collector", "image": image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", "tenant-metrics", "qlab"}, "securityContext": hardened(), "resources": monResources("192Mi"), "volumeMounts": []M{{"name": "token", "mountPath": secretPath, "readOnly": true}}}

	volumes = append(volumes, M{"name": "host-stats", "configMap": M{"name": "qlab-host", "optional": true}})
	exporter["volumeMounts"] = append(exporter["volumeMounts"].([]M), M{"name": "host-stats", "mountPath": "/run/qlab-host", "readOnly": true})
	exporter["env"] = []M{{"name": "QLAB_TENANTS", "value": strings.Join(tenants, " ")}}
	prom := M{"name": "prometheus", "image": "docker.io/prom/prometheus:v3.17.0", "imagePullPolicy": "IfNotPresent", "securityContext": hardened(), "resources": monResources("384Mi"),
		"args":           []string{"--config.file=/config/prometheus.yml", "--storage.tsdb.path=/prometheus", "--storage.tsdb.retention.time=7d", "--storage.tsdb.retention.size=512MB", "--query.max-concurrency=4"},
		"volumeMounts":   []M{{"name": "config", "mountPath": "/config", "readOnly": true}, {"name": "data", "mountPath": "/prometheus"}},
		"readinessProbe": M{"httpGet": M{"path": "/-/ready", "port": 9090}, "periodSeconds": 4}}
	policy := object("cilium.io/v2", "CiliumNetworkPolicy", selfNS, name, M{
		"endpointSelector": M{"matchLabels": M{"app": name}},
		"ingress":          []M{{"fromEndpoints": []M{{"matchLabels": M{"app": grafana}}}, "toPorts": []M{{"ports": []M{{"port": "9090", "protocol": "TCP"}}}}}},
		"egress":           []M{{"toEntities": []string{"kube-apiserver", "host"}, "toPorts": []M{{"ports": []M{{"port": "6443", "protocol": "TCP"}}}}}},
	})

	policy["spec"].(M)["ingress"].([]M)[0]["fromEndpoints"] = []M{{"matchLabels": M{"app": grafana}}, {"matchLabels": M{"app": notifyName}}}
	for i, edgeName := range deployedEdges() {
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
		spec["egress"] = append(spec["egress"].([]M), appMetricsEgress(t))
	}
	spec["ingress"] = append(spec["ingress"].([]M), proxyIngress())
	service := monService(name, 9090)
	service["spec"].(M)["ports"] = append(service["spec"].(M)["ports"].([]M), proxyPort())
	return monApply(resources, policy, monPVC(name), service, M{"apiVersion": "v1", "kind": "ConfigMap", "metadata": monMeta(name), "data": files}, monDeploy(name, 65534, []M{prom, exporter, metricsProxy()}, volumes, M{"serviceAccountName": name}, files))
}

func persisted(name string) ([]byte, error) {
	path := dir + "/" + name
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		b = []byte(rand.Text() + rand.Text())
		err = state.Save(path, b)
	}
	return b, err
}

func installMonitoring(resources applier, image string, tenants []string, editor map[string][]byte, ca keyPair) error {
	var state struct{ Domain, GrafanaClient string }
	raw, err := os.ReadFile("/etc/qlab/access.json")
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, &state) != nil || state.GrafanaClient == "" {
		return errors.New("run bootstrap access with the installation domain to enable Grafana OIDC")
	}
	if err = installProm(resources, image, tenants); err != nil {
		return err
	}
	if err = monApply(resources, logResources(tenants)...); err != nil {
		return err
	}
	if err = deployNotifier(resources, image); err != nil {
		return err
	}
	host := "grafana.self." + state.Domain
	edge, err := getPair(dir+"/grafana-tls.json", host, &ca)
	if err != nil {
		return err
	}
	password, err := persisted("grafana-admin")
	if err != nil {
		return err
	}
	key, err := persisted("grafana-key")
	if err != nil {
		return err
	}
	reader, err := token("reader", "read:repository")
	if err != nil {
		return err
	}
	syncData := map[string][]byte{"reader": []byte(reader), "password": password}
	for _, k := range []string{"access.json", "access-ca.crt", "traefik", "tenants"} {
		syncData[k] = editor[k]
	}
	settings := map[string][]byte{"GF_SECURITY_ADMIN_PASSWORD": password, "GF_SECURITY_SECRET_KEY": key, "GF_AUTH_GENERIC_OAUTH_CLIENT_SECRET": []byte(state.GrafanaClient)}
	auth := "https://auth." + state.Domain + "/api/oidc/"
	env := []M{}
	for k, v := range map[string]string{
		"GF_SERVER_ROOT_URL": "https://" + host + "/", "GF_SERVER_DOMAIN": host,
		"GF_SECURITY_ADMIN_USER": "qlab-local-root", "GF_SECURITY_COOKIE_SECURE": "true", "GF_SECURITY_COOKIE_SAMESITE": "lax",
		"GF_AUTH_ANONYMOUS_ENABLED": "false", "GF_AUTH_DISABLE_LOGIN_FORM": "true", "GF_AUTH_OAUTH_AUTO_LOGIN": "true",
		"GF_USERS_ALLOW_SIGN_UP": "false", "GF_USERS_ALLOW_ORG_CREATE": "false", "GF_USERS_AUTO_ASSIGN_ORG_ROLE": "Viewer", "GF_USERS_AUTO_ASSIGN_ORG": "true",
		"GF_USERS_VIEWERS_CAN_EDIT": "false", "GF_USERS_EDITORS_CAN_ADMIN": "false",
		"GF_AUTH_GENERIC_OAUTH_ENABLED": "true", "GF_AUTH_GENERIC_OAUTH_NAME": "QLab", "GF_AUTH_GENERIC_OAUTH_AUTO_LOGIN": "true",
		"GF_AUTH_GENERIC_OAUTH_CLIENT_ID": "grafana", "GF_AUTH_GENERIC_OAUTH_ALLOW_SIGN_UP": "true", "GF_AUTH_GENERIC_OAUTH_SCOPES": "openid email profile",
		"GF_AUTH_GENERIC_OAUTH_AUTH_URL": auth + "authorization", "GF_AUTH_GENERIC_OAUTH_TOKEN_URL": auth + "token", "GF_AUTH_GENERIC_OAUTH_API_URL": auth + "userinfo",
		"GF_AUTH_GENERIC_OAUTH_LOGIN_ATTRIBUTE_PATH": "preferred_username", "GF_AUTH_GENERIC_OAUTH_USE_PKCE": "true", "GF_AUTH_GENERIC_OAUTH_AUTH_STYLE": "InHeader",
		"GF_AUTH_GENERIC_OAUTH_SKIP_ORG_ROLE_SYNC": "true", "GF_AUTH_GENERIC_OAUTH_TLS_CLIENT_CA": "/trust/access-ca.crt",
		"GF_ANALYTICS_REPORTING_ENABLED": "false", "GF_ANALYTICS_CHECK_FOR_UPDATES": "false", "GF_ANALYTICS_CHECK_FOR_PLUGIN_UPDATES": "false", "GF_PLUGINS_PREINSTALL_DISABLED": "true",
		"GF_PUBLIC_DASHBOARDS_ENABLED": "false", "GF_SNAPSHOTS_ENABLED": "false", "GF_SERVER_ENABLE_GZIP": "true",
	} {
		env = append(env, M{"name": k, "value": v})
	}
	sort.Slice(env, func(i, j int) bool { return env[i]["name"].(string) < env[j]["name"].(string) })
	main := M{"name": grafana, "image": "docker.io/grafana/grafana:13.4.1", "imagePullPolicy": "IfNotPresent", "securityContext": hardened(), "resources": monResources("768Mi"), "env": env,
		"envFrom":        []M{{"secretRef": M{"name": "grafana-config"}}},
		"volumeMounts":   []M{{"name": "data", "mountPath": "/var/lib/grafana"}, {"name": "tmp", "mountPath": "/tmp"}, {"name": "trust", "mountPath": "/trust", "readOnly": true}},
		"readinessProbe": M{"httpGet": M{"path": "/api/health", "port": 3000}, "periodSeconds": 5, "timeoutSeconds": 4}}
	sync := M{"name": "sync",
		"readinessProbe": M{"exec": M{"command": []string{"/opt/qlab/gitops", "worker-ready"}}, "periodSeconds": 10, "timeoutSeconds": 4},
		"image":          image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", "grafana-sync"}, "resources": monResources("192Mi"), "securityContext": hardened(),
		"env":          []M{{"name": "CREDENTIALS_DIRECTORY", "value": "/run/qlab"}},
		"volumeMounts": []M{{"name": "status", "mountPath": "/run/status"}, {"name": "sync", "mountPath": "/run/qlab", "readOnly": true}}}
	volumes := []M{{"name": "status", "emptyDir": M{}}, {"name": "data", "persistentVolumeClaim": M{"claimName": grafana}}, {"name": "tmp", "emptyDir": M{}}, {"name": "sync", "secret": M{"secretName": "grafana-sync", "defaultMode": 0440}},
		{"name": "trust", "secret": M{"secretName": "grafana-sync", "items": []M{{"key": "access-ca.crt", "path": "access-ca.crt"}}}}}
	aliases := []M{{"ip": string(editor["traefik"]), "hostnames": []string{"auth." + state.Domain}}}
	path := M{"path": "/", "pathType": "Prefix", "backend": M{"service": M{"name": grafana, "port": M{"number": 3000}}}}
	ing := object("networking.k8s.io/v1", "Ingress", selfNS, grafana, M{"ingressClassName": "traefik", "rules": []M{{"host": host, "http": M{"paths": []M{path}}}}, "tls": []M{{"hosts": []string{host}, "secretName": "grafana-tls"}}})
	ing["metadata"].(M)["annotations"] = M{"traefik.ingress.kubernetes.io/router.entrypoints": "websecure", "traefik.ingress.kubernetes.io/router.tls": "true"}
	policy := editorPolicy(M{"app": grafana})
	policy["metadata"] = monMeta(grafana)
	spec := policy["spec"].(M)
	spec["ingress"].([]M)[0]["ports"] = []M{{"port": 3000}}
	eg := spec["egress"].([]M)
	eg[1] = metricsEgress()
	spec["egress"] = append(eg, logEgress())
	if err = monApply(resources, policy, monPVC(grafana), monService(grafana, 3000),
		M{"apiVersion": "v1", "kind": "Secret", "metadata": monMeta("grafana-sync"), "data": syncData},
		M{"apiVersion": "v1", "kind": "Secret", "metadata": monMeta("grafana-config"), "data": settings},
		M{"apiVersion": "v1", "kind": "Secret", "metadata": monMeta("grafana-tls"), "type": "kubernetes.io/tls", "data": map[string][]byte{"tls.crt": edge.Cert, "tls.key": edge.Key}},
		monDeploy(grafana, 472, []M{main, sync}, volumes, M{"hostAliases": aliases}, []any{settings, syncData}), ing); err != nil {
		return err
	}
	for _, n := range []string{"prom-qlab", "qlab-logs", grafana} {
		if _, err = kubecli.Run(nil, "-n", selfNS, "rollout", "status", "deployment/"+n, "--timeout=3m"); err != nil {
			return err
		}
	}
	// Stop legacy replicas before inventory cleanup. PVCs are retained.
	for _, t := range tenants {
		if t == "qlab" {
			continue
		}
		name := "deployment/prom-" + t
		found, e := kubecli.Run(nil, "-n", selfNS, "get", name, "--ignore-not-found", "-o", "name")
		if e != nil {
			return e
		}
		if len(found) > 0 {
			if _, e = kubecli.Run(nil, "-n", selfNS, "scale", name, "--replicas=0"); e != nil {
				return e
			}
		}
	}
	return nil
}
