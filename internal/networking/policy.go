package networking

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
	"k8s.io/apimachinery/pkg/util/validation"
)

type endpoint struct {
	AllowPublic  bool `yaml:"allowPublic"`
	Applications []string
	DNSNames     []string `yaml:"dnsNames"`
	Ports        []string
}
type Rules struct {
	Application string
	Ingress     []struct{ From endpoint }
	Egress      []struct{ To endpoint }
}

var portPattern = regexp.MustCompile("^(TCP|UDP)/([1-9][0-9]{0,4})$")

func ports(list []string) ([]M, error) {
	if len(list) == 0 {
		return nil, errors.New("ports required")
	}
	var out []M
	seen := map[string]bool{}
	for _, s := range list {
		m := portPattern.FindStringSubmatch(s)
		if m == nil || seen[s] {
			return nil, fmt.Errorf("invalid or duplicate port %q", s)
		}
		seen[s] = true
		n, _ := strconv.Atoi(m[2])
		if n > 65535 {
			return nil, errors.New("port exceeds 65535")
		}
		out = append(out, M{"protocol": m[1], "port": n})
	}
	return out, nil
}
func appPeer(name string) M { return M{"podSelector": M{"matchLabels": M{"app": "app-" + name}}} }
func Render(domain, tenant, name string, b []byte) ([]M, error) {
	var cfg Rules
	if config.Decode(b, &cfg) != nil || cfg.Application != name {
		return nil, errors.New("application must match network filename, check YAML fields")
	}
	ns := "tenant-" + tenant
	var in, out []M
	var targets []M
	rule := func(e endpoint, dir string) error {
		if dir == "to" && e.AllowPublic {
			return errors.New("allowPublic only applies to ingress")
		}
		ps, err := ports(e.Ports)
		if err != nil {
			return err
		}
		if len(e.DNSNames) > 0 {
			if dir != "to" || len(e.Applications) > 0 {
				return errors.New("dnsNames only in separate egress rules")
			}
			for _, host := range e.DNSNames {
				_, ipErr := netip.ParseAddr(host)
				if ipErr == nil || len(validation.IsDNS1123Subdomain(host)) > 0 || !strings.Contains(host, ".") || host == domain || strings.HasSuffix(host, "."+domain) || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".svc") {
					return fmt.Errorf("expected external DNS name, got %q", host)
				}
				for _, p := range ps {
					if p["protocol"] != "TCP" {
						return errors.New("dnsNames requires TCP")
					}
					port := M{"ports": []M{{"port": fmt.Sprint(p["port"]), "protocol": "TCP"}}}
					// On shared HTTPS frontends require the configured TLS server name as well as the resolved address.
					if p["port"] == 443 {
						port["serverNames"] = []string{host}
					}
					targets = append(targets, M{"toFQDNs": []M{{"matchName": host}}, "toPorts": []M{port}})
				}
			}
			return nil
		}
		if len(e.Applications) == 0 {
			return errors.New("empty application list")
		}
		var peers []M
		for _, app := range e.Applications {
			if !endpoints.Name.MatchString(app) {
				return errors.New("invalid local application")
			}
			peers = append(peers, appPeer(app))
		}
		r := M{dir: peers, "ports": ps}
		if dir == "from" {
			in = append(in, r)
		} else {
			out = append(out, r)
		}
		return nil
	}
	for _, i := range cfg.Ingress {
		if err := rule(i.From, "from"); err != nil {
			return nil, err
		}
	}
	for _, e := range cfg.Egress {
		if err := rule(e.To, "to"); err != nil {
			return nil, err
		}
	}
	policy := M{"podSelector": appPeer(name)["podSelector"], "policyTypes": []string{"Ingress", "Egress"}}
	if len(in) > 0 {
		policy["ingress"] = in
	}
	items := []M{manifests.Object("networking.k8s.io/v1", "NetworkPolicy", ns, "network-"+name, policy)}
	if len(targets) > 0 {
		if len(targets) > 64 {
			return nil, errors.New("too many DNS destinations")
		}
		items = append(items, manifests.Object("cilium.io/v2", "CiliumNetworkPolicy", ns, "external-"+name, M{"endpointSelector": appPeer(name)["podSelector"], "egress": targets}))
	}
	if len(out) > 0 {
		policy["egress"] = out
	}
	return items, nil
}

// DNS interception supplies the IP identities used by toFQDNs. Keep cluster
// DNS operational for every workload. DNS replies alone grant no connections.
func DNSPolicy(ns string, pods M) M {
	resolver := M{"matchLabels": M{"k8s:io.kubernetes.pod.namespace": "kube-system", "k8s:k8s-app": "kube-dns"}}
	port := M{"ports": []M{{"port": "53", "protocol": "ANY"}}, "rules": M{"dns": []M{{"matchPattern": "*"}}}}
	restricted := []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "168.63.129.16/32"}
	return manifests.Object("cilium.io/v2", "CiliumNetworkPolicy", ns, "apps-dns", M{
		"endpointSelector": pods,
		"egress":           []M{{"toEndpoints": []M{resolver}, "toPorts": []M{port}}},
		"egressDeny":       []M{{"toCIDR": restricted}, {"toEntities": []string{"host", "remote-node"}}},
	})
}

// CNPG reaches postgres across namespaces. API server webhooks originate
// from the local node. CI and tenant clients must use the Traefik routes.
func SystemIngress(ns string) M {
	allowed := map[string][]string{
		"qlab-auth":   {"qlab-auth", "kube-system", "qlab-self", "qlab-git"},
		"qlab-git":    {"qlab-git", "kube-system", "qlab-system", "argocd", "qlab-self"},
		"qlab-infra":  {"qlab-infra", "qlab-system", "qlab-auth", "qlab-git", "qlab-self"},
		"qlab-system": {"qlab-system", "qlab-infra", "qlab-git"},
	}
	var peers []M
	for _, name := range allowed[ns] {
		peer := M{"namespaceSelector": M{"matchLabels": M{"kubernetes.io/metadata.name": name}}}
		if name == "kube-system" {
			peer["podSelector"] = M{"matchLabels": M{"app.kubernetes.io/name": "traefik"}}
		}
		peers = append(peers, peer)
	}
	return manifests.Object("networking.k8s.io/v1", "NetworkPolicy", ns, "qlab-system-ingress", M{"podSelector": M{}, "policyTypes": []string{"Ingress"}, "ingress": []M{{"from": peers}}})
}

// Treat every granted ingress as usable. A sender can enable its egress at
// any time. Check both PR types so publishing an existing client also requires
// the recipient's opt-in. Track indirect paths through intermediate apps.
func CheckExposure(public []string, rules []Rules) error {
	type edge struct {
		target  string
		allowed bool
	}
	links := map[string][]edge{}
	for _, cfg := range rules {
		for _, r := range cfg.Ingress {
			for _, src := range r.From.Applications {
				links[src] = append(links[src], edge{cfg.Application, r.From.AllowPublic})
			}
		}
	}
	seen := map[string]bool{}
	for len(public) > 0 {
		src := public[0]
		public = public[1:]
		if seen[src] {
			continue
		}
		seen[src] = true
		for _, e := range links[src] {
			if !e.allowed {
				return fmt.Errorf("public path %s to %s requires allowPublic on receiver", src, e.target)
			}
			public = append(public, e.target)
		}
	}
	return nil
}

type M = map[string]any
