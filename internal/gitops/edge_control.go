package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/gateway"
	"github.com/qlab-platform/qlab-core/internal/manifests"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const edgeControl = "qlab-gateway-controller"

// RBAC grants patch on a single pre-created ConfigMap. Serving pods mount
// it read-only and have neither a service account token nor Git credentials.
func ControlEdge() error {
	a, tenants, err := watcherAPI("reader")
	if err != nil {
		return err
	}
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return err
	}
	cfg.Timeout = 10 * time.Second
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	domain := strings.TrimPrefix(a.url, "https://git.")
	for {
		err := func() error {
			nodes, err := a.nodes()
			if err != nil {
				return err
			}
			routes, err := gatewayRoutes(domain, a, tenants)
			if err != nil {
				return err
			}
			b, err := json.Marshal(gateway.Snapshot{Nodes: nodes, Routes: routes, Until: time.Now().UTC().Add(150 * time.Second)})
			if err != nil {
				return err
			}
			patch, err := json.Marshal(M{"data": M{"snapshot": string(b)}})
			if err != nil {
				return err
			}
			if _, err = client.CoreV1().ConfigMaps(selfNS).Patch(context.Background(), gateway.RouteMap, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
				return err
			}
			return os.WriteFile(heartbeat, []byte("ready"), 0600)
		}()
		if err != nil {
			fmt.Fprintln(os.Stderr, "gateway policy:", err)
		}
		time.Sleep(20 * time.Second)
	}
}

func deployController(resources applier, image string, names []string, trust map[string][]byte) error {
	reader, err := token("reader", "read:repository")
	if err != nil {
		return err
	}
	data := map[string][]byte{"access.json": trust["access.json"], "access-ca.crt": trust["access-ca.crt"], "traefik": trust["traefik"], "tenants": []byte(strings.Join(names, " ")), "reader": []byte(reader)}
	const group = "rbac.authorization.k8s.io"
	meta := manifests.Meta(edgeControl)
	dep := workerDeployment(edgeControl, image, data)
	pod := dep["spec"].(M)["template"].(M)["spec"].(M)
	pod["automountServiceAccountToken"] = true
	pod["containers"].([]M)[0]["command"] = []string{"/opt/qlab/gitops", "control-gateway"}
	policy := workerPolicy(edgeControl)
	if err = manifests.ApplyAll(resources,
		M{"apiVersion": "v1", "kind": "ConfigMap", "metadata": manifests.Meta(gateway.RouteMap)},
		M{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": meta, "automountServiceAccountToken": false},
		M{"apiVersion": group + "/v1", "kind": "Role", "metadata": meta, "rules": []M{{"apiGroups": []string{""}, "resources": []string{"configmaps"}, "resourceNames": []string{gateway.RouteMap}, "verbs": []string{"patch"}}}},
		M{"apiVersion": group + "/v1", "kind": "RoleBinding", "metadata": meta, "roleRef": M{"apiGroup": group, "kind": "Role", "name": edgeControl}, "subjects": []M{{"kind": "ServiceAccount", "name": edgeControl, "namespace": selfNS}}},
		M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta(edgeControl + "-credentials"), "data": data}, policy, dep); err != nil {
		return err
	}
	_, err = kubecli.Run(nil, "-n", selfNS, "rollout", "status", "deployment/"+edgeControl, "--timeout=2m")
	return err
}

func gatewayRoutes(base string, a api, tenants []string) (map[string]gateway.Target, error) {

	out := map[string]gateway.Target{}
	for _, prefix := range []string{"git.", "auth.", "grafana.self.", "envs.self."} {
		h := prefix + base
		out[h] = gateway.Target{Host: h, Platform: true}
	}
	claimed := map[string]string{}
	for _, tenant := range tenants {
		files, err := a.edgeSnapshot(tenant + "/publications")
		if err != nil {
			return nil, err
		}
		for k, b := range files {
			if !strings.HasPrefix(k, "domains/") {
				continue
			}
			z := strings.TrimSuffix(strings.TrimPrefix(k, "domains/"), ".yaml")
			var c domainClaim
			if validZone(z, base) && config.Decode(b, &c) == nil && c.Enabled && verifyZone(z, a.challenge(tenant, z)) {
				if claimed[z] != "" {
					return nil, errors.New("domain conflict")
				}
				claimed[z] = tenant
			}
		}
		for k, b := range files {
			if !strings.HasPrefix(k, "routes/") {
				continue
			}
			name := strings.TrimSuffix(strings.TrimPrefix(k, "routes/"), ".yaml")
			var p publication
			if !label.MatchString(name) || config.Decode(b, &p) != nil || p.Visibility == "none" {
				continue
			}
			if _, err := route(base, tenant, name, b); err != nil {
				return nil, err
			}
			host := name + "." + tenant + ".apps." + base
			target := gateway.Target{Host: p.origin(host), Gateways: p.Gateways}
			if p.DefaultDomain == nil || *p.DefaultDomain {
				out[host] = target
			}
			for _, h := range p.Domains {
				if claimed[zone(h)] != tenant {
					continue
				}
				if _, ok := out[h]; ok {
					return nil, errors.New("host conflict")
				}
				out[h] = target
			}
		}
	}
	return out, nil
}
