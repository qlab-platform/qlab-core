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
	"github.com/qlab-platform/qlab-core/internal/manifests"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const edgeControl = "qlab-gateway-controller"
const routeMap = "qlab-edge-routes"

type routeSnapshot struct {
	Nodes  map[string]edgeNode
	Routes map[string]edgeTarget
	Until  time.Time
}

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
	s := edgeServer{domain: strings.TrimPrefix(a.url, "https://git.")}
	for {
		err := func() error {
			nodes, err := a.nodes()
			if err != nil {
				return err
			}
			routes, err := s.routes(a, tenants)
			if err != nil {
				return err
			}
			b, err := json.Marshal(routeSnapshot{nodes, routes, time.Now().UTC().Add(150 * time.Second)})
			if err != nil {
				return err
			}
			patch, err := json.Marshal(M{"data": M{"snapshot": string(b)}})
			if err != nil {
				return err
			}
			if _, err = client.CoreV1().ConfigMaps(selfNS).Patch(context.Background(), routeMap, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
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

func (s *edgeServer) refreshPeer(name string, pinned edgeNode) error {
	var snap routeSnapshot
	b, err := os.ReadFile("/run/policy/snapshot")
	if err != nil || json.Unmarshal(b, &snap) != nil || !snap.Until.After(time.Now()) || snap.Until.After(time.Now().Add(3*time.Minute)) {
		return errors.New("waiting for current gateway policy")
	}
	n := snap.Nodes[name]
	if n.Endpoint != pinned.Endpoint || n.PublicKey != pinned.PublicKey {
		n = edgeNode{}
	}
	s.mu.Lock()
	t := s.tunnels[name]
	if t != nil && t.node != n {
		delete(s.tunnels, name)
		s.table.Store(nil)
	}
	s.mu.Unlock()
	if t != nil && t.node != n {
		t.close()
		t = nil
	}
	if n.Enabled && t == nil {
		t, err = s.start(name, n)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.tunnels[name] = t
		s.mu.Unlock()
	}
	if !n.Enabled {
		snap.Routes = nil
	}
	s.observePolicy(n, snap.Routes)
	s.table.Store(&edgeTable{snap.Routes, snap.Until})
	return nil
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
		M{"apiVersion": "v1", "kind": "ConfigMap", "metadata": manifests.Meta(routeMap)},
		M{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": meta, "automountServiceAccountToken": false},
		M{"apiVersion": group + "/v1", "kind": "Role", "metadata": meta, "rules": []M{{"apiGroups": []string{""}, "resources": []string{"configmaps"}, "resourceNames": []string{routeMap}, "verbs": []string{"patch"}}}},
		M{"apiVersion": group + "/v1", "kind": "RoleBinding", "metadata": meta, "roleRef": M{"apiGroup": group, "kind": "Role", "name": edgeControl}, "subjects": []M{{"kind": "ServiceAccount", "name": edgeControl, "namespace": selfNS}}},
		M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta(edgeControl + "-credentials"), "data": data}, policy, dep); err != nil {
		return err
	}
	_, err = kubecli.Run(nil, "-n", selfNS, "rollout", "status", "deployment/"+edgeControl, "--timeout=2m")
	return err
}
