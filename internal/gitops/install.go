package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/gateway"

	"github.com/qlab-platform/qlab-core/internal/notifications"
	"github.com/qlab-platform/qlab-core/internal/observability"

	"github.com/qlab-platform/qlab-core/internal/registry"

	"github.com/qlab-platform/qlab-core/internal/certificates"

	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/environments"
	"github.com/qlab-platform/qlab-core/internal/installer"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/networking"
	"github.com/qlab-platform/qlab-core/internal/state"
)

const selfNS = manifests.SelfNS

type applier = manifests.Applier
type standalone struct{}

func (standalone) Apply(obj any) error { return kubecli.Apply(obj) }

func Install(extra string) error {
	return installer.Run(func(session *installer.Session) error { return installPlatform(extra, session) })
}
func installPlatform(extra string, resources applier) error {
	for _, ns := range []string{"qlab-auth", "qlab-git", "qlab-infra", "qlab-system"} {
		if err := kubecli.Apply(networking.SystemIngress(ns)); err != nil {
			return err
		}
	}
	if err := ensureBot(); err != nil {
		return err
	}
	a, err := connect()
	if err != nil {
		return err
	}
	if err = registry.ConfigureNode(strings.TrimPrefix(a.url, "https://"), dir); err != nil {
		return err
	}
	// Endpoints may lag behind the Deployment rollout at Traefik.
	for attempt := 0; attempt < 30; attempt++ {
		err = a.call("GET", "/version", nil, nil)
		if err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		return fmt.Errorf("Forgejo ingress readiness: %w", err)
	}
	fmt.Println("Configuring Forgejo organizations and protected repositories")
	if err = a.createRepos(); err != nil {
		return err
	}
	if err = retireOwners(); err != nil {
		return err
	}
	names, err := configureTenants(a, extra)
	if err != nil {
		return err
	}
	if err = a.wiki(); err != nil {
		return err
	}
	fmt.Println("Installing Argo CD Core")
	d, err := directory()
	if err != nil {
		return err
	}
	admin := d.Users["administrator"]
	admin.Groups = []string{"forgejo-admins", "administrators"}
	if err = installCore(a.url, admin); err != nil {
		return err
	}
	if err = app(a, repo, "qlab-auth", "qlab-users", []M{{"group": "", "kind": "Secret"}}); err != nil {
		return err
	}
	for _, n := range names {
		if err = configureTenant(a, n); err != nil {
			return err
		}
	}
	for _, tenant := range names {
		for _, part := range []string{"deployments", "publications", "resources", "network"} {
			if err = waitSync("qlab-" + part + "-" + tenant); err != nil {
				return err
			}
		}
	}
	if err = waitSync("qlab-users"); err != nil {
		return err
	}
	if err = installServices(resources, a, names); err != nil {
		return err
	}

	fmt.Println("Repositories ready", a.url+"/qlab/users")
	return state.Save(dir+"/enabled", []byte("qlab/users\n"))
}
func installServices(resources applier, a api, tenants []string) error {
	if err := environments.EnsureSops(); err != nil {
		return err
	}
	for _, t := range tenants {
		if !label.MatchString(t) {
			return errors.New("invalid tenant")
		}
		if _, err := environments.Identity(t); os.IsNotExist(err) {
			_, files, e := a.snapshot(t)
			if e != nil {
				return e
			}
			for path := range files {
				if strings.HasPrefix(path, "secrets/") {
					return fmt.Errorf("restore age key for %s", t)
				}
			}
			key, e := age.GenerateX25519Identity()
			if e != nil {
				return e
			}
			if e = state.Save(environments.KeyPath(t), []byte(key.String()+"\n")); e != nil {
				return e
			}
		} else if err != nil {
			return err
		}
	}
	ca, err := certificates.LoadOrCreate(dir+"/apps-ca.json", "", nil)
	if err != nil {
		return err
	}
	pair, err := certificates.LoadOrCreate(dir+"/env-tls.json", environments.EditorHost(a.url), &ca)
	if err != nil {
		return err
	}
	edge, err := certificates.LoadOrCreate(dir+"/env-ingress.json", environments.EditorHost(a.url), &ca)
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
	conf, err := json.Marshal(M{"Domain": strings.TrimPrefix(a.url, "https://git.")})
	if err != nil {
		return err
	}
	data := map[string][]byte{"access.json": conf, "env.crt": pair.Cert, "env.key": pair.Key, "env-web": []byte(tokenValue), "tenants": []byte(strings.Join(tenants, " "))}
	for _, file := range []string{"traefik", "access-ca.crt"} {
		path := dir + "/" + file
		if file == "access-ca.crt" {
			path = "/etc/qlab/access-ca.crt"
		}
		if data[file], err = os.ReadFile(path); err != nil {
			return err
		}
	}
	for _, t := range tenants {
		if data["age-"+t], err = os.ReadFile(environments.KeyPath(t)); err != nil {
			return err
		}
	}
	var grafana observability.GrafanaAccess
	return (installer.Services{
		Editor:        func() error { return environments.DeployEditor(resources, a.url, image, data, ca.Cert, edge) },
		Workers:       func() error { return installWorkers(resources, image, tenants, data) },
		Gateway:       func() error { return installEdge(resources, image, tenants) },
		CheckGrafana:  grafana.Load,
		Prometheus:    func() error { return installProm(resources, image, tenants) },
		Logs:          func() error { return manifests.ApplyAll(resources, observability.LogResources(tenants)...) },
		Notifications: func() error { return notifications.Install(resources, image) },
		Grafana: func() error {
			return grafana.Install(resources, image, dir, data, ca, func() (string, error) { return token("reader", "read:repository") })
		},
		MonitoringReady: func() error { return observability.WaitReadyAndRetireLegacy(tenants) },
	}).Run()
}

func installProm(resources applier, image string, tenants []string) error {
	return observability.InstallProm(resources, image, tenants, gateway.DeployedEdges(), notifications.Name)
}
