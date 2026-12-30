package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/observability/prometheus"

	"github.com/qlab-platform/qlab-core/internal/observability/logging"

	"encoding/json"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/certificates"
	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/environments"
	"github.com/qlab-platform/qlab-core/internal/gateway"
	"github.com/qlab-platform/qlab-core/internal/installer"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/notifications"
	"github.com/qlab-platform/qlab-core/internal/observability"
	"github.com/qlab-platform/qlab-core/internal/registry"
	"github.com/qlab-platform/qlab-core/internal/state"
)

const selfNS = manifests.SelfNS

type applier = manifests.Applier
type standalone struct{}

func (standalone) Apply(obj any) error { return kubecli.Apply(obj) }

type Platform struct{ repo repositoryAdmin }

func (p *Platform) Connect() error {
	if err := ensureBot(); err != nil {
		return err
	}
	a, err := connect()
	if err != nil {
		return err
	}
	if err = registry.ConfigureNode(strings.TrimPrefix(a.URL, "https://"), dir); err != nil {
		return err
	}
	// Endpoints may lag behind the Deployment rollout at Traefik.
	for attempt := 0; attempt < 30; attempt++ {
		err = a.Call("GET", "/version", nil, nil)
		if err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		return fmt.Errorf("Forgejo ingress readiness: %w", err)
	}
	p.repo = a
	return nil
}
func (p *Platform) Repositories(extra string) ([]string, error) {
	a := p.repo
	var err error
	fmt.Println("Configuring Forgejo organizations and protected repositories")
	if err = a.createRepos(); err != nil {
		return nil, err
	}
	if err = retireOwners(); err != nil {
		return nil, err
	}
	names, err := configureTenants(a, extra)
	if err != nil {
		return nil, err
	}
	if err = a.wiki(); err != nil {
		return nil, err
	}
	return names, nil
}
func (p *Platform) Applications() error {
	a := p.repo
	fmt.Println("Installing Argo CD Core")
	d, err := directory()
	if err != nil {
		return err
	}
	admin := d.Users["administrator"]
	admin.Groups = []string{"forgejo-admins", "administrators"}
	if err = installCore(a.URL, admin); err != nil {
		return err
	}
	if err = app(a, repo, "qlab-auth", "qlab-users", []M{{"group": "", "kind": "Secret"}}); err != nil {
		return err
	}
	return nil
}
func (p *Platform) Tenant(name string) error   { return configureTenant(p.repo, name) }
func (p *Platform) WaitSync(name string) error { return waitSync(name) }
func (p *Platform) MarkEnabled() error {
	a := p.repo
	fmt.Println("Repositories ready", a.URL+"/qlab/users")
	return state.Save(dir+"/enabled", []byte("qlab/users\n"))
}
func (p *Platform) Services(resources applier, tenants []string) error {
	a := p.repo
	if err := environments.EnsureSops(); err != nil {
		return err
	}
	if err := environments.EnsureKeys(tenants, reviewer{a.Client}.snapshot); err != nil {
		return err
	}
	ca, err := certificates.LoadOrCreate(dir+"/apps-ca.json", "", nil)
	if err != nil {
		return err
	}
	pair, err := certificates.LoadOrCreate(dir+"/env-tls.json", environments.EditorHost(a.URL), &ca)
	if err != nil {
		return err
	}
	edge, err := certificates.LoadOrCreate(dir+"/env-ingress.json", environments.EditorHost(a.URL), &ca)
	if err != nil {
		return err
	}
	image, err := environments.ImportImage()
	if err != nil {
		return err
	}
	tokenValue, err := token("env-web", "write:repository,read:user,write:issue")
	if err != nil {
		return err
	}
	conf, err := json.Marshal(M{"Domain": strings.TrimPrefix(a.URL, "https://git.")})
	if err != nil {
		return err
	}
	trust := map[string][]byte{"access.json": conf, "tenants": []byte(strings.Join(tenants, " "))}
	for _, file := range []string{"traefik", "access-ca.crt"} {
		path := dir + "/" + file
		if file == "access-ca.crt" {
			path = "/etc/qlab/access-ca.crt"
		}
		if trust[file], err = os.ReadFile(path); err != nil {
			return err
		}
	}
	data := maps.Clone(trust)
	data["env-web"] = []byte(tokenValue)
	for _, t := range tenants {
		if data["age-"+t], err = os.ReadFile(environments.KeyPath(t)); err != nil {
			return err
		}
	}
	var grafana observability.GrafanaAccess
	return (installer.Services{
		Editor: func() error {
			editor := maps.Clone(data)
			editor["env.crt"] = pair.Cert
			editor["env.key"] = pair.Key
			return environments.DeployEditor(resources, a.URL, image, editor, ca.Cert, edge)
		},
		Workers:       func() error { return installWorkers(resources, image, tenants, data) },
		Gateway:       func() error { return installEdge(resources, image, tenants) },
		CheckGrafana:  grafana.Load,
		Prometheus:    func() error { return installProm(resources, image, tenants) },
		Logs:          func() error { return manifests.ApplyAll(resources, logging.LogResources(tenants)...) },
		Notifications: func() error { return notifications.Install(resources, image) },
		Grafana: func() error {
			return grafana.Install(resources, image, dir, trust, ca, func() (string, error) { return token("reader", "read:repository") })
		},
		MonitoringReady: func() error { return observability.WaitReadyAndRetireLegacy(tenants) },
	}).Run()
}

func installProm(resources applier, image string, tenants []string) error {
	return prometheus.InstallProm(resources, image, tenants, gateway.DeployedEdges(), notifications.Name)
}
