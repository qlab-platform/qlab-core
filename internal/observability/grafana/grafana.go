package grafana

import (
	"github.com/qlab-platform/qlab-core/internal/observability/prometheus"

	"github.com/qlab-platform/qlab-core/internal/observability/logging"

	"sort"

	"github.com/qlab-platform/qlab-core/internal/manifests"
)

func GrafanaResources(image, domain string, settings, syncData map[string][]byte, cert, key []byte) []M {
	host := "grafana.self." + domain
	auth := "https://auth." + domain + "/api/oidc/"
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
	main := M{"name": grafana, "image": "docker.io/grafana/grafana:13.4.1", "imagePullPolicy": "IfNotPresent", "securityContext": manifests.Hardened(), "resources": manifests.Resources("768Mi"), "env": env,
		"envFrom":        []M{{"secretRef": M{"name": "grafana-config"}}},
		"volumeMounts":   []M{{"name": "data", "mountPath": "/var/lib/grafana"}, {"name": "tmp", "mountPath": "/tmp"}, {"name": "trust", "mountPath": "/trust", "readOnly": true}},
		"readinessProbe": M{"httpGet": M{"path": "/api/health", "port": 3000}, "periodSeconds": 5, "timeoutSeconds": 4}}
	sync := M{"name": "sync",
		"readinessProbe": M{"exec": M{"command": []string{"/opt/qlab/gitops", "worker-ready"}}, "periodSeconds": 10, "timeoutSeconds": 4},
		"image":          image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", "grafana-sync"}, "resources": manifests.Resources("192Mi"), "securityContext": manifests.Hardened(),
		"env":          []M{{"name": "CREDENTIALS_DIRECTORY", "value": "/run/qlab"}},
		"volumeMounts": []M{{"name": "status", "mountPath": "/run/status"}, {"name": "sync", "mountPath": "/run/qlab", "readOnly": true}}}
	volumes := []M{{"name": "status", "emptyDir": M{}}, {"name": "data", "persistentVolumeClaim": M{"claimName": grafana}}, {"name": "tmp", "emptyDir": M{}}, {"name": "sync", "secret": M{"secretName": "grafana-sync", "defaultMode": 0440}},
		{"name": "trust", "secret": M{"secretName": "grafana-sync", "items": []M{{"key": "access-ca.crt", "path": "access-ca.crt"}}}}}
	aliases := []M{{"ip": string(syncData["traefik"]), "hostnames": []string{"auth." + domain}}}
	path := M{"path": "/", "pathType": "Prefix", "backend": M{"service": M{"name": grafana, "port": M{"number": 3000}}}}
	ing := manifests.Object("networking.k8s.io/v1", "Ingress", selfNS, grafana, M{"ingressClassName": "traefik", "rules": []M{{"host": host, "http": M{"paths": []M{path}}}}, "tls": []M{{"hosts": []string{host}, "secretName": "grafana-tls"}}})
	ing["metadata"].(M)["annotations"] = M{"traefik.ingress.kubernetes.io/router.entrypoints": "websecure", "traefik.ingress.kubernetes.io/router.tls": "true"}
	policy := manifests.Policy(grafana, grafana, []manifests.IngressRule{manifests.FromTraefik(3000)}, []manifests.EgressRule{manifests.ToTraefik(), prometheus.MetricsEgress(), manifests.ToDNS(), logging.LogEgress()})
	return []M{policy, manifests.PVC(grafana), manifests.Service(grafana, 3000),
		M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta("grafana-sync"), "data": syncData},
		M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta("grafana-config"), "data": settings},
		M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta("grafana-tls"), "type": "kubernetes.io/tls", "data": map[string][]byte{"tls.crt": cert, "tls.key": key}},
		manifests.Deployment(grafana, 472, []M{main, sync}, volumes, M{"hostAliases": aliases}, []any{settings, syncData}), ing}
}

const selfNS = manifests.SelfNS

type M = manifests.M

const grafana = "grafana"
