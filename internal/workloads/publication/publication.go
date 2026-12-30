package publication

import (
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"

	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"k8s.io/apimachinery/pkg/util/validation"
)

type M = map[string]any
type Publication struct {
	Application   string
	Visibility    string
	Domains       []string
	Gateways      []string
	DefaultDomain *bool `yaml:"defaultDomain"`
}

func Render(domain, tenant, name string, b []byte) ([]M, error) {
	cfg := Publication{Visibility: "private"}
	if config.Decode(b, &cfg) != nil {
		return nil, errors.New("invalid publication YAML")
	}
	if cfg.Visibility == "none" {
		return nil, nil
	}
	if err := cfg.validateEdge(domain); err != nil {
		return nil, err
	}
	if !endpoints.Name.MatchString(cfg.Application) {
		return nil, errors.New("invalid application")
	}
	host := cfg.Origin(name + "." + tenant + ".apps." + domain)
	if domain == "" || len(validation.IsDNS1123Subdomain(host)) > 0 {
		return nil, errors.New("invalid publication domain")
	}
	ns := "tenant-" + tenant
	middlewares := ns + "-qlab-scrub@kubernetescrd"
	switch cfg.Visibility {
	case "public":
	case "private", "internal":
		middlewares = ns + "-qlab-" + cfg.Visibility + "@kubernetescrd," + middlewares
	default:
		return nil, errors.New("visibility must be public, internal, private or none")
	}
	path := M{"path": "/", "pathType": "Prefix", "backend": M{"service": M{"name": "app-" + cfg.Application, "port": M{"number": 80}}}}
	rule := M{"host": host, "http": M{"paths": []M{path}}}
	ing := manifests.Object("networking.k8s.io/v1", "Ingress", ns, "route-"+name, M{
		"ingressClassName": "traefik", "rules": []M{rule}, "tls": []M{{"hosts": []string{host}, "secretName": "qlab-apps-tls"}}})
	ing["metadata"].(M)["annotations"] = M{
		"traefik.ingress.kubernetes.io/router.entrypoints": "websecure",
		"traefik.ingress.kubernetes.io/router.tls":         "true",
		"traefik.ingress.kubernetes.io/router.middlewares": middlewares,
	}
	return []M{ing}, nil
}

// Traefik constructs the ForwardAuth headers. Only Authelia can supply the
// authenticated identity and groups. Never trust a browser's Remote-* headers.
func authorize(domain, upstream string, client *http.Client) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		deny := func(code int) { http.Error(w, http.StatusText(code), code) }
		host := strings.TrimSuffix(strings.ToLower(r.Header.Get("X-Forwarded-Host")), ":443")
		suffix := ".apps." + domain
		parts := strings.Split(strings.TrimSuffix(host, suffix), ".")
		if !strings.HasSuffix(host, suffix) || len(parts) != 2 || !endpoints.Name.MatchString(parts[0]) || !endpoints.Name.MatchString(parts[1]) || r.Header.Get("X-Forwarded-Proto") != "https" || (r.URL.Path != "/internal" && r.URL.Path != "/private") {
			deny(403)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), "GET", upstream, nil)
		if err != nil {
			deny(503)
			return
		}
		for _, h := range []string{"Cookie", "X-Forwarded-For", "X-Forwarded-Method", "X-Forwarded-Uri", "X-Forwarded-Proto", "Accept", "User-Agent"} {
			req.Header[h] = r.Header.Values(h)
		}
		req.Header.Set("X-Forwarded-Host", host)
		resp, err := client.Do(req)
		if err != nil {
			deny(503)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			location := resp.Header.Get("Location")
			if !strings.HasPrefix(location, "https://auth."+domain+"/") {
				deny(403)
				return
			}
			w.Header().Set("Location", location)
			w.WriteHeader(resp.StatusCode)
			return
		}
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			deny(resp.StatusCode)
			return
		}
		if resp.StatusCode/100 != 2 || resp.Header.Get("Remote-User") == "" {
			deny(503)
			return
		}
		if r.URL.Path == "/private" {
			allowed := false
			for _, g := range strings.Split(resp.Header.Get("Remote-Groups"), ",") {
				if strings.TrimSpace(g) == parts[1] {
					allowed = true
				}
			}
			if !allowed {
				deny(403)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func Serve(domain string) error {
	c := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	server := http.Server{Addr: ":8080", ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 30 * time.Second, Handler: authorize(domain, "http://authelia.qlab-auth.svc.cluster.local:9091/api/authz/forward-auth", c)}
	return server.ListenAndServe()
}

func InstallGate(domain, sum string) error {
	const ns = "qlab-auth"
	const name = "publication-auth"
	labels := M{"app": name}
	container := M{"name": "gate", "image": "quay.io/argoproj/argocd:v3.6.7", "command": []string{"/opt/qlab", "publication-auth", domain},
		"readinessProbe":  M{"tcpSocket": M{"port": 8080}, "periodSeconds": 2},
		"securityContext": M{"runAsUser": 999, "runAsNonRoot": true, "readOnlyRootFilesystem": true, "allowPrivilegeEscalation": false, "capabilities": M{"drop": []string{"ALL"}}, "seccompProfile": M{"type": "RuntimeDefault"}},
		"volumeMounts":    []M{{"name": "bin", "mountPath": "/opt/qlab", "readOnly": true}}}
	pod := M{"automountServiceAccountToken": false, "containers": []M{container}, "volumes": []M{{"name": "bin", "hostPath": M{"path": "/opt/qlab/gitops", "type": "File"}}}}
	tpl := M{"metadata": M{"labels": labels, "annotations": M{"qlab.io/version": sum}}, "spec": pod}
	if err := kubecli.Apply(manifests.Object("apps/v1", "Deployment", ns, name, M{"selector": M{"matchLabels": labels}, "template": tpl})); err != nil {
		return err
	}
	if err := kubecli.Apply(manifests.Object("v1", "Service", ns, name, M{"selector": labels, "ports": []M{{"port": 8080, "targetPort": 8080}}})); err != nil {
		return err
	}
	_, err := kubecli.Run(nil, "-n", ns, "rollout", "status", "deploy/"+name, "--timeout=3m")
	return err
}
func InstallMiddlewares(tenant string) error {
	ns := "tenant-" + tenant
	headers := M{"customRequestHeaders": M{"Cookie": "", "Remote-User": "", "Remote-Groups": "", "Remote-Email": "", "Remote-Name": ""}, "customResponseHeaders": M{"Set-Cookie": ""}}
	if err := kubecli.Apply(manifests.Object("traefik.io/v1alpha1", "Middleware", ns, "qlab-scrub", M{"headers": headers})); err != nil {
		return err
	}
	for _, mode := range []string{"internal", "private"} {
		auth := M{"address": fmt.Sprintf("http://publication-auth.qlab-auth.svc.cluster.local:8080/%s", mode), "maxResponseBodySize": 65536, "trustForwardHeader": false, "authRequestHeaders": []string{"Accept", "Cookie", "User-Agent"}}
		if err := kubecli.Apply(manifests.Object("traefik.io/v1alpha1", "Middleware", ns, "qlab-"+mode, M{"forwardAuth": auth})); err != nil {
			return err
		}
	}
	return nil
}

// The per-tenant wildcard also covers the reserved internal origin. Its
// first label starts with a digit and cannot collide with user route names.
func (p Publication) Origin(host string) string {
	if p.DefaultDomain != nil && !*p.DefaultDomain {
		return "0-edge-" + host
	}
	return host
}
