package observability

import "github.com/qlab-platform/qlab-core/internal/manifests"

const TenantHeader = "X-QLab-Tenant"

func metricsProxy() M {
	return M{"name": "tenant-proxy", "image": "quay.io/prometheuscommunity/prom-label-proxy:v0.16.2",
		"args":      []string{"-insecure-listen-address=:8080", "-upstream=http://127.0.0.1:9090", "-label=tenant", "-header-name=" + TenantHeader, "-enable-label-apis", "-error-on-replace"},
		"resources": manifests.Resources("128Mi"), "securityContext": manifests.Hardened(),
		"readinessProbe": M{"tcpSocket": M{"port": 8080}, "periodSeconds": 4}}
}
func proxyPort() M { return M{"name": "tenant", "port": 8080, "targetPort": 8080} }
func proxyIngress() M {
	return M{"fromEndpoints": []M{{"matchLabels": M{"app": grafana}}}, "toPorts": []M{{"ports": []M{{"port": "8080", "protocol": "TCP"}}}}}
}
func MetricsEgress() M {
	return M{"to": []M{{"podSelector": M{"matchLabels": M{"app": "prom-qlab"}}}}, "ports": []M{{"port": 9090}, {"port": 8080}}}
}

func MetricsSource(t string) M {
	settings := M{"timeInterval": "30s", "httpMethod": "POST"}
	source := M{"uid": "qlab-metrics", "type": "prometheus", "access": "proxy", "name": "Prometheus", "url": "http://prom-qlab:9090", "isDefault": true, "jsonData": settings}
	if t != "qlab" {
		source["url"] = "http://prom-qlab:8080"
		settings["httpHeaderName1"] = TenantHeader
		source["secureJsonData"] = M{"httpHeaderValue1": t}
	}
	return source
}
