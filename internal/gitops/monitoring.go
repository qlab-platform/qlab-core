package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/certificates"

	"crypto/rand"
	"encoding/json"
	"errors"
	"os"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/notifications"
	"github.com/qlab-platform/qlab-core/internal/observability"
	"github.com/qlab-platform/qlab-core/internal/state"
)

func persisted(name string) ([]byte, error) {
	path := dir + "/" + name
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		b = []byte(rand.Text() + rand.Text())
		err = state.Save(path, b)
	}
	return b, err
}

func installMonitoring(resources applier, image string, tenants []string, editor map[string][]byte, ca certificates.Pair) error {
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
	if err = manifests.ApplyAll(resources, observability.LogResources(tenants)...); err != nil {
		return err
	}
	if err = notifications.Install(resources, image); err != nil {
		return err
	}
	host := "grafana.self." + state.Domain
	edge, err := certificates.LoadOrCreate(dir+"/grafana-tls.json", host, &ca)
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
	if err = manifests.ApplyAll(resources, observability.GrafanaResources(image, state.Domain, settings, syncData, edge.Cert, edge.Key)...); err != nil {
		return err
	}
	for _, n := range []string{"prom-qlab", "qlab-logs", "grafana"} {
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

func installProm(resources applier, image string, tenants []string) error {
	return observability.InstallProm(resources, image, tenants, deployedEdges(), notifications.Name)
}
