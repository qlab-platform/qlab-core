package observability

import (
	"github.com/qlab-platform/qlab-core/internal/observability/grafana"

	"crypto/rand"
	"encoding/json"
	"errors"
	"os"

	"github.com/qlab-platform/qlab-core/internal/certificates"
	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/state"
)

func persisted(dir, name string) ([]byte, error) {
	path := dir + "/" + name
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		b = []byte(rand.Text() + rand.Text())
		err = state.Save(path, b)
	}
	return b, err
}

type GrafanaAccess struct{ Domain, GrafanaClient string }

func (state *GrafanaAccess) Load() error {
	raw, err := os.ReadFile("/etc/qlab/access.json")
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, state) != nil || state.GrafanaClient == "" {
		return errors.New("run bootstrap access with the installation domain to enable Grafana OIDC")
	}
	return nil
}

func (state GrafanaAccess) Install(resources manifests.Applier, image, dir string, trust map[string][]byte, ca certificates.Pair, readToken func() (string, error)) error {
	host := "grafana.self." + state.Domain
	edge, err := certificates.LoadOrCreate(dir+"/grafana-tls.json", host, &ca)
	if err != nil {
		return err
	}
	password, err := persisted(dir, "grafana-admin")
	if err != nil {
		return err
	}
	key, err := persisted(dir, "grafana-key")
	if err != nil {
		return err
	}
	reader, err := readToken()
	if err != nil {
		return err
	}
	syncData := map[string][]byte{"reader": []byte(reader), "password": password}
	for _, k := range []string{"access.json", "access-ca.crt", "traefik", "tenants"} {
		syncData[k] = trust[k]
	}
	settings := map[string][]byte{"GF_SECURITY_ADMIN_PASSWORD": password, "GF_SECURITY_SECRET_KEY": key, "GF_AUTH_GENERIC_OAUTH_CLIENT_SECRET": []byte(state.GrafanaClient)}
	if err = manifests.ApplyAll(resources, grafana.GrafanaResources(image, state.Domain, settings, syncData, edge.Cert, edge.Key)...); err != nil {
		return err
	}
	return nil
}

func WaitReadyAndRetireLegacy(tenants []string) error {
	for _, n := range []string{"prom-qlab", "qlab-logs", "grafana"} {
		if _, err := kubecli.Run(nil, "-n", manifests.SelfNS, "rollout", "status", "deployment/"+n, "--timeout=3m"); err != nil {
			return err
		}
	}
	// Stop legacy replicas before inventory cleanup. PVCs are retained.
	for _, t := range tenants {
		if t == "qlab" {
			continue
		}
		name := "deployment/prom-" + t
		found, e := kubecli.Run(nil, "-n", manifests.SelfNS, "get", name, "--ignore-not-found", "-o", "name")
		if e != nil {
			return e
		}
		if len(found) > 0 {
			if _, e = kubecli.Run(nil, "-n", manifests.SelfNS, "scale", name, "--replicas=0"); e != nil {
				return e
			}
		}
	}
	return nil
}
