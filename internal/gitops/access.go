package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/workloads/publication"

	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"

	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/gitops/approvals"
	"github.com/qlab-platform/qlab-core/internal/networking"
	"github.com/qlab-platform/qlab-core/internal/workloads"
)

type tree = forgejo.Tree
type entry = forgejo.Entry

func (a api) deployment(tenant, name string) (workloads.Deployment, error) {
	var d workloads.Deployment
	if !label.MatchString(name) {
		return d, errors.New("invalid application")
	}
	var v struct{ Content string }
	if err := a.Call("GET", "/repos/"+tenant+"/deployments/contents/apps/"+name+".yaml?ref=main", nil, &v); err != nil {
		return d, err
	}
	raw, err := base64.StdEncoding.DecodeString(v.Content)
	if err != nil || config.Decode(raw, &d) != nil {
		return d, errors.New("invalid deployment")
	}
	return d, nil
}

func (a api) allowed(tenant, kind, name string, old, next []byte) error {
	denied := errors.New("invalid tenant configuration")
	if next != nil {
		if len(next) == 0 {
			return errors.New("empty file")
		}
		if _, err := resources(strings.TrimPrefix(a.URL, "https://git."), tenant, kind, name, next); err != nil {
			return err
		}
	}
	switch kind {
	case "deployments":
		var d workloads.Deployment
		if next == nil {
			return errors.New("stop with replicas: 0")
		}
		if config.Decode(next, &d) != nil || d.LegacyOwners.Kind != 0 {
			return errors.New("remove owners and assign roles in access/users.yaml")
		}
	case "publications":
		for _, b := range [][]byte{old, next} {
			if b == nil {
				continue
			}
			var p publication.Publication
			if config.Decode(b, &p) != nil {
				return denied
			}
			if p.Application == "" && p.Visibility == "none" {
				if old == nil {
					return denied
				}
				continue
			}
			_, err := a.deployment(tenant, p.Application)
			if err != nil {
				return denied
			}
		}
	case "network":
		_, err := a.deployment(tenant, name)
		if err != nil {
			return denied
		}
		if next != nil {
			var cfg networking.Rules
			if config.Decode(next, &cfg) != nil {
				return denied
			}
			var peers []string
			for _, r := range cfg.Ingress {
				peers = append(peers, r.From.Applications...)
			}
			for _, r := range cfg.Egress {
				peers = append(peers, r.To.Applications...)
			}
			for _, peer := range peers {
				if _, err = a.deployment(tenant, peer); err != nil {
					return errors.New("unknown peer")
				}
			}
		}
	default:
		return denied
	}
	return nil
}
func (a api) review(tenant, kind string, pr pull) error {
	service := approvals.Service{Repository: a.Client, SigningKey: a.signingKey(), Authorize: a.authorize, Validate: a.validateReview}
	return service.Review(tenant, kind, pr)
}

func (a api) validateReview(tenant, kind, path string, pr pull, before, after tree) ([]string, error) {
	var err error
	// Compare complete snapshots, including both sides of any rename.
	roles := []string{kind}
	if kind == "publications" {
		roles = publicationRoles(before, after)
		if len(roles) == 0 {
			return nil, errors.New("empty change")
		}
		if err = a.checkDomains(tenant, path, before, after, pr.Number); err != nil {
			return nil, err
		}
	}
	if kind == "deployments" {
		roles, err = a.deploymentRoles(tenant, before, after)
		if err != nil {
			return nil, err
		}
	}
	if kind == "access" {
		if err = a.validateAccess(tenant, path, before, after); err != nil {
			return nil, err
		}
	} else {
		if err = a.validateChanges(tenant, kind, path, before, after); err != nil {
			return nil, err
		}
	}
	return roles, nil
}
func (a api) validateChanges(tenant, kind, path string, before, after tree) error {
	var err error
	changed := 0
	prefix := map[string]string{"deployments": "apps/", "publications": "routes/", "network": ""}[kind]
	for key := range before {
		if _, ok := after[key]; !ok {
			after[key] = entry{}
		}
	}
	for key, f := range after {
		prev := before[key]
		if prev.SHA == f.SHA {
			continue
		}
		changed++
		if kind == "publications" && strings.HasPrefix(key, "domains/") {
			continue
		}
		if kind == "deployments" && (strings.HasPrefix(key, "envs/") || strings.HasPrefix(key, "secrets/")) {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, prefix), ".yaml")
		if !label.MatchString(name) || key != prefix+name+".yaml" {
			return errors.New("invalid file path")
		}
		var old, next []byte
		if prev.SHA != "" {
			old, err = a.Blob(path, prev)
			if err != nil {
				return err
			}
		}
		if f.SHA != "" {
			next, err = a.Blob(path, f)
			if err != nil {
				return err
			}
		}
		if err = a.allowed(tenant, kind, name, old, next); err != nil {
			return err
		}
	}
	if changed == 0 {
		return errors.New("empty change")
	}
	if kind == "network" || kind == "publications" {
		if err = a.exposure(tenant, kind, after); err != nil {
			return err
		}
	}
	return nil
}

func (a api) poll(tenant, kind string) error {
	path := "/repos/" + tenant + "/" + kind
	var prs []pull
	if err := a.Call("GET", path+"/pulls?state=open&limit=50", nil, &prs); err != nil {
		return err
	}
	for _, pr := range prs {
		if err := a.review(tenant, kind, pr); err != nil {
			fmt.Fprintf(os.Stderr, "%s #%d: %v\n", path, pr.Number, err)
		}
	}
	return nil
}
func watcherAPI(credential string) (api, []string, error) {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	if dir == "" {
		return api{}, nil, errors.New("missing credentials")
	}
	ip, err := os.ReadFile(dir + "/traefik")
	if err != nil {
		return api{}, nil, err
	}
	a, err := connection(dir+"/access.json", dir+"/access-ca.crt", string(ip))
	if err != nil {
		return api{}, nil, err
	}
	token, err := os.ReadFile(dir + "/" + credential)
	if err != nil {
		return api{}, nil, err
	}
	a.Token = strings.TrimSpace(string(token))
	if a.Token == "" {
		return api{}, nil, errors.New("empty Forgejo credential")
	}
	tenants, err := os.ReadFile(dir + "/tenants")
	if err != nil {
		return api{}, nil, err
	}
	return a, strings.Fields(string(tenants)), nil
}
func Watch() error {
	a, tenants, err := watcherAPI("env-web")
	if err != nil {
		return err
	}
	return workerLoop("qlab-access", 12*time.Second, tenants, func(name string) error {
		var failures []error
		for _, repo := range tenantRepos {
			if err := a.poll(name, repo); err != nil {
				failures = append(failures, err)
			}
		}
		return errors.Join(failures...)
	})
}

// Stop the previous authorizer before enabling tenant-wide roles.
func retireOwners() error {
	const path = "/etc/systemd/system/qlab-owners.service"
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := exec.Command("systemctl", "disable", "--now", "qlab-owners.service").Run(); err != nil {
		return err
	}
	return os.Remove(path)
}

// Validate the complete resulting environment, including unchanged siblings.
// Require independent role checks for mixed PRs and code using secrets.
func (a api) deploymentRoles(tenant string, before, after tree) ([]string, error) {
	var apps, envs bool
	targets := map[string]bool{}
	for k := range before {
		if _, ok := after[k]; !ok && strings.HasPrefix(k, "apps/") {
			return nil, errors.New("stop with replicas: 0")
		}
	}
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	for k := range keys {
		if before[k].SHA == after[k].SHA {
			continue
		}
		folder, file, _ := strings.Cut(k, "/")
		switch folder {
		case "apps":
			apps = true
			if after["secrets/"+file].SHA != "" || before["secrets/"+file].SHA != "" {
				envs = true
			}
		case "envs", "secrets":
			name := strings.TrimSuffix(file, ".yaml")
			if !label.MatchString(name) || file != name+".yaml" {
				return nil, errors.New("invalid env path")
			}
			targets[name] = true
			envs = true
		default:
			return nil, errors.New("unsupported deployment path")
		}
	}
	for app := range targets {
		if _, _, err := a.envFiles(tenant, app, after); err != nil {
			return nil, err
		}
	}
	var roles []string
	if apps {
		roles = append(roles, "deployments")
	}
	if envs {
		roles = append(roles, "envs")
	}
	if len(roles) == 0 {
		return nil, errors.New("no changes")
	}
	return roles, nil
}

type pull = approvals.Pull

func (a api) signingKey() string {
	if a.approvalKey != "" {
		return a.approvalKey
	}
	return a.Token
}
func (a api) approvalBody(tenant string, pr pull, user string) string {
	return approvals.Body(a.signingKey(), tenant, pr, user)
}
func (a api) webApprover(tenant string, pr pull, body string) string {
	return approvals.Approver(a.signingKey(), tenant, pr, body)
}
