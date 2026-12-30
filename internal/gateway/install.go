package gateway

import (
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"

	"crypto/ecdh"
	"crypto/rand"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/state"

	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed gateway.sh
var RemoteSetup string

const edgeName = "qlab-gateway"
const dir = "/etc/qlab/gitops"

func PeerKey(name string) (*ecdh.PrivateKey, error) {
	if !endpoints.Name.MatchString(name) {
		return nil, errors.New("invalid gateway name")
	}
	path := dir + "/edge-peer-" + name + ".key"
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		key, e := ecdh.X25519().GenerateKey(rand.Reader)
		if e != nil {
			return nil, e
		}
		raw = key.Bytes()
		raw[0] &= 248
		raw[31] &= 127
		raw[31] |= 64
		err = state.Save(path, raw)
	}
	if err != nil {
		return nil, err
	}
	return ecdh.X25519().NewPrivateKey(raw)
}

type Installation struct {
	LoadNodes        func() (string, map[string]Node, error)
	DeployController func(map[string][]byte) error
}

func (in Installation) Apply(resources manifests.Applier, image string) error {
	_, legacyErr := os.Stat(dir + "/edge.key")
	keys, err := filepath.Glob(dir + "/edge-peer-*.key")
	if err != nil {
		return err
	}
	if os.IsNotExist(legacyErr) && len(keys) == 0 {
		return nil
	}
	domain, nodes, err := in.LoadNodes()
	if err != nil {
		return err
	}
	var ids []string
	for k := range nodes {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	// Keep the existing deployment and certificate PVC for the original peer.
	binding := dir + "/edge-primary"
	raw, err := os.ReadFile(binding)
	if os.IsNotExist(err) && len(ids) > 0 {
		if legacyErr == nil && len(ids) > 1 {
			return errors.New("migrate shared legacy WireGuard keys individually before enabling multiple peers")
		}
		raw = []byte(ids[0])
		if legacyErr == nil {
			old, e := os.ReadFile(dir + "/edge.key")
			if e != nil {
				return e
			}
			if e = state.Save(dir+"/edge-peer-"+ids[0]+".key", old); e != nil {
				return e
			}
		}
		if err = state.Save(binding, raw); err != nil {
			return err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	trust := map[string][]byte{}

	trust["access.json"], err = json.Marshal(M{"Domain": domain})
	if err != nil {
		return err
	}
	for k, p := range map[string]string{"access-ca.crt": "/etc/qlab/access-ca.crt", "roots": "/etc/ssl/certs/ca-certificates.crt", "apps-ca.crt": "/etc/qlab/apps-ca.crt", "traefik": dir + "/traefik"} {
		trust[k], err = os.ReadFile(p)
		if err != nil {
			return err
		}
	}
	if err = in.DeployController(trust); err != nil {
		return err
	}
	var apps []string
	for _, id := range ids {
		app := "qlab-edge-" + id
		if id == string(raw) {
			app = edgeName
		}
		n := nodes[id]
		if _, err = os.Stat(dir + "/edge-peer-" + id + ".key"); err != nil {
			return fmt.Errorf("enroll %s using install-gateway first", id)
		}
		key, err := PeerKey(id)
		if err != nil {
			return err
		}
		data := map[string][]byte{"key": key.Bytes()}
		for k, v := range trust {
			if k != "access.json" {
				data[k] = v
			}
		}
		data["peer"], err = json.Marshal(n)
		if err != nil {
			return err
		}
		if err = DeployPeer(resources, image, domain, app, id, n, data); err != nil {
			return err
		}
		apps = append(apps, app)
	}
	return state.Save(dir+"/edge-apps", []byte(strings.Join(apps, " ")))
}
func DeployedEdges() []string {
	b, _ := os.ReadFile(dir + "/edge-apps")
	return strings.Fields(string(b))
}
func Metrics() ([]byte, error) {
	var out []byte
	for _, app := range DeployedEdges() {
		ip, err := kubecli.Run(nil, "-n", manifests.SelfNS, "get", "svc", app, "-o", "jsonpath={.spec.clusterIP}")
		if err != nil {
			return nil, err
		}
		data, err := kubecli.Run(nil, "-n", manifests.SelfNS, "exec", "deploy/prom-qlab", "-c", "prometheus", "--", "wget", "-T", "6", "-qO-", "http://"+string(ip)+":9103/metrics")
		if err != nil {
			return nil, err
		}
		out = append(out, data...)
	}
	return out, nil
}

// Keep each CNAME pool homogeneous. A publications-only gateway must never
// receive traffic intended for a platform endpoint.
func Health() error {
	edges := DeployedEdges()
	if len(edges) == 0 {
		fmt.Println("Gateway: not configured")
		return nil
	}
	b, err := Metrics()
	if err != nil {
		return err
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "qlab_gateway_up{") || strings.HasPrefix(line, "qlab_gateway_https_up{") || strings.HasPrefix(line, "qlab_gateway_firewall_drops{") || strings.HasPrefix(line, "qlab_gateway_cert_expiry_seconds{") {
			fmt.Println(line)
			if strings.HasPrefix(line, "qlab_gateway_up{") && strings.HasSuffix(line, " 1") {
				n++
			}
		}
	}
	if n != len(edges) {
		return errors.New("gateway unavailable")
	}
	return nil
}
