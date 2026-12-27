package gitops

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/state"
	"gopkg.in/yaml.v3"
)

func (a api) ensure(path, post string, body M) error {
	err := a.call("GET", path, nil, nil)
	if err == notFound {
		return a.call("POST", post, body, nil)
	}
	return err
}
func (a api) file(slug, name, content string) error {
	path := "/repos/" + slug + "/contents/" + name
	err := a.call("GET", path, nil, nil)
	if err == notFound {
		return a.call("POST", path, M{"branch": "main", "message": "Initialize " + name, "content": base64.StdEncoding.EncodeToString([]byte(content))}, nil)
	}
	return err
}
func (a api) org(org, team string, names []string) (string, error) {
	path := "/orgs/" + org
	visibility := "private"
	if org == "qlab" {
		visibility = "public"
	}
	if err := a.ensure(path, "/orgs", M{"username": org, "visibility": visibility}); err != nil {
		return "", err
	}
	// Do not write a user directory into an unrelated organization.
	var owners []struct{ Login string }
	var orgTeams []struct {
		Name       string
		ID         int
		Permission string
	}
	if err := a.call("GET", path+"/teams?limit=50", nil, &orgTeams); err != nil {
		return "", err
	}
	authorized := false
	for _, t := range orgTeams {
		if t.Permission == "owner" {
			if err := a.call("GET", "/teams/"+strconv.Itoa(t.ID)+"/members?limit=50", nil, &owners); err != nil {
				return "", err
			}
			for _, u := range owners {
				if u.Login == bot {
					authorized = true
				}
			}
		}
	}
	if !authorized {
		return "", fmt.Errorf("automation does not own %s", org)
	}
	teamID := func() (string, error) {
		var teams []struct {
			ID   int
			Name string
		}
		if err := a.call("GET", path+"/teams?limit=50", nil, &teams); err != nil {
			return "", err
		}
		for _, t := range teams {
			if t.Name == team {
				return strconv.Itoa(t.ID), nil
			}
		}
		return "", notFound
	}
	id, err := teamID()
	if err == notFound {
		if err = a.call("POST", path+"/teams", M{"name": team, "permission": "write", "units": []string{"repo.code", "repo.issues", "repo.pulls", "repo.wiki"}}, nil); err != nil {
			return "", err
		}
		id, err = teamID()
	}
	if err != nil {
		return "", err
	}
	for _, name := range names {
		slug := org + "/" + name
		rp := "/repos/" + slug
		public := slug == "qlab/resources"
		if name == "access" {
			var existing struct {
				Description string
				Default     string `json:"default_branch"`
			}
			if err = a.call("GET", rp, nil, &existing); err == nil {
				if existing.Description != "QLab · access" || existing.Default != "main" {
					return "", fmt.Errorf("refusing to adopt %s", slug)
				}
			} else if err != notFound {
				return "", err
			}
		}
		if err = a.ensure(rp, path+"/repos", M{"name": name, "private": !public, "auto_init": true, "default_branch": "main", "description": "QLab · " + name}); err != nil {
			return "", err
		}
		var info struct{ Private bool }
		if err = a.call("GET", rp, nil, &info); err != nil {
			return "", err
		}
		if !public && !info.Private {
			return "", fmt.Errorf("refusing public repository %s", slug)
		}
		if err = a.call("PATCH", rp, M{"has_wiki": true, "has_actions": false, "globally_editable_wiki": false}, nil); err != nil {
			return "", err
		}
		// Initialize and protect main before granting members write access.
		if name == "access" {
			if err = a.file(slug, "users.yaml", "users:\n  administrator:\n    roles: [deployments, network, publications]\n"); err != nil {
				return "", err
			}
		}
		if org != "qlab" {
			if err = a.protect(slug, ""); err != nil {
				return "", err
			}
		}
		if err = a.call("PUT", "/teams/"+id+"/repos/"+slug, nil, nil); err != nil {
			return "", err
		}
	}
	if err = a.call("GET", "/users/administrator", nil, nil); err == nil {
		if err = a.call("PUT", "/teams/"+id+"/members/administrator", nil, nil); err != nil {
			return "", err
		}
	} else if err != notFound {
		return "", err
	}
	return id, nil
}

func (a api) protect(slug, team string) error {
	path := "/repos/" + slug + "/branch_protections"
	rule := M{"rule_name": "main", "enable_push": false, "enable_push_whitelist": false, "enable_merge_whitelist": true, "merge_whitelist_teams": []string{team}, "required_approvals": 0, "apply_to_admins": true}
	if slug == "qlab/gateways" {
		rule["merge_whitelist_usernames"] = []string{bot}
	}
	if team == "" {
		rule["merge_whitelist_teams"] = []string{}
		rule["merge_whitelist_usernames"] = []string{bot}
	}
	err := a.call("GET", path+"/main", nil, nil)
	if err == notFound {
		return a.call("POST", path, rule, nil)
	}
	if err != nil {
		return err
	}
	return a.call("PATCH", path+"/main", rule, nil)
}

func directory() (Directory, error) {
	var d Directory
	b, err := kubecli.Run(nil, "-n", "qlab-auth", "get", "secret", "authelia-users", "-o", "jsonpath={.data.users\\.yaml}")
	if err != nil {
		return d, err
	}
	data, err := base64.StdEncoding.DecodeString(string(b))
	if err != nil {
		return d, err
	}
	if err = decode(data, &d); err != nil {
		return d, err
	}
	if d.Users["administrator"].Password == "" {
		return d, errors.New("administrator required")
	}
	return d, nil
}

func (a api) createRepos() error {
	d, err := directory()
	if err != nil {
		return err
	}
	admin := d.Users["administrator"]
	delete(d.Users, "administrator")
	b, err := yaml.Marshal(d)
	if err != nil {
		return err
	}
	if _, err = merge(b, admin); err != nil {
		return err
	}
	if _, err = a.org("qlab", "administrators", []string{"users", "resources", "gateways"}); err != nil {
		return fmt.Errorf("qlab org: %w", err)
	}
	if err = a.file(repo, "users.yaml", string(b)); err != nil {
		return fmt.Errorf("users.yaml: %w", err)
	}
	for _, slug := range []string{"qlab/users", "qlab/resources", "qlab/gateways"} {
		team := "administrators"
		if err = a.protect(slug, team); err != nil {
			return fmt.Errorf("protect %s: %w", slug, err)
		}
	}
	return nil
}

func installPlatform(extra string) error {
	for _, ns := range []string{"qlab-auth", "qlab-git", "qlab-infra", "qlab-system"} {
		if err := apply(systemIngress(ns)); err != nil {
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
	if err = registryNode(strings.TrimPrefix(a.url, "https://")); err != nil {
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
	names, err := tenants(a, extra)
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
	if err = installEnvs(a, names); err != nil {
		return err
	}

	fmt.Println("Repositories ready", a.url+"/qlab/users")
	return state.Save(dir+"/enabled", []byte("qlab/users\n"))
}
func Generate() error {
	if os.Getenv("ARGOCD_APP_NAME") == "qlab-users" {
		return generateUsers()
	}
	return generateWorkloads(os.Getenv("ARGOCD_APP_NAME"))
}
