package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/observability/discovery"

	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/networking"
	"github.com/qlab-platform/qlab-core/internal/state"
	"github.com/qlab-platform/qlab-core/internal/tenants"
	"github.com/qlab-platform/qlab-core/internal/workloads/publication"
)

func configureTenant(a repositoryAdmin, name string) error {
	ns := "tenant-" + name
	if err := kubecli.Apply(M{"apiVersion": "v1", "kind": "Namespace", "metadata": M{"name": ns, "labels": M{"pod-security.kubernetes.io/enforce": "restricted", "pod-security.kubernetes.io/audit": "restricted", "pod-security.kubernetes.io/warn": "restricted"}}}); err != nil {
		return err
	}
	if err := a.registry(name); err != nil {
		return fmt.Errorf("registry %s: %w", name, err)
	}
	if err := appTLS(name, strings.TrimPrefix(a.URL, "https://git.")); err != nil {
		return err
	}
	if err := publication.InstallMiddlewares(name); err != nil {
		return err
	}
	// Do not let a tenant's applications reach other namespaces or the host.

	peer := func(namespace string) M {
		return M{"namespaceSelector": M{"matchLabels": M{"kubernetes.io/metadata.name": namespace}}}
	}
	traefik := peer("kube-system")
	traefik["podSelector"] = M{"matchLabels": M{"app.kubernetes.io/name": "traefik"}}
	pods := M{"matchExpressions": []M{{"key": "app", "operator": "Exists"}}}
	pol := M{"podSelector": pods, "policyTypes": []string{"Ingress", "Egress"}, "ingress": []M{{"from": []M{traefik}, "ports": []M{{"port": "http", "protocol": "TCP"}}}}}
	pol["ingress"] = append(pol["ingress"].([]M), discovery.AppMetricsIngress())
	if err := kubecli.Apply(networking.DNSPolicy(ns, pods)); err != nil {
		return err
	}
	if err := kubecli.Apply(manifests.Object("networking.k8s.io/v1", "NetworkPolicy", ns, "apps", pol)); err != nil {
		return err
	}
	if _, err := kubecli.Run(nil, "-n", ns, "delete", "networkpolicy", "proxy-default", "--ignore-not-found"); err != nil {
		return err
	}
	// Give operator-generated init containers defaults before quota admission.
	if err := kubecli.Apply(tenants.DefaultLimits(ns)); err != nil {
		return err
	}
	for _, kind := range []string{"resources", "deployments", "publications", "network"} {
		slug := name + "/" + kind
		var kinds []M
		switch kind {
		case "resources":
			slug = "qlab/resources"
			kinds = []M{{"group": "postgresql.cnpg.io", "kind": "Cluster"}, {"group": "", "kind": "ResourceQuota"}}
		case "deployments":
			kinds = []M{{"group": "apps", "kind": "Deployment"}, {"group": "", "kind": "Service"}}
		case "network":
			kinds = []M{{"group": "networking.k8s.io", "kind": "NetworkPolicy"}, {"group": "cilium.io", "kind": "CiliumNetworkPolicy"}}
		case "publications":
			kinds = []M{{"group": "networking.k8s.io", "kind": "Ingress"}}
		}
		if err := app(a, slug, ns, "qlab-"+kind+"-"+name, kinds); err != nil {
			return err
		}
		if kind == "resources" {
			if _, err := kubecli.Run(nil, "-n", ns, "wait", "--for=create", "resourcequota/compute", "--timeout=2m"); err != nil {
				return err
			}
			if _, err := kubecli.Run(nil, "-n", ns, "wait", `--for=jsonpath={.spec.hard.requests\.storage}`, "resourcequota/compute", "--timeout=2m"); err != nil {
				return err
			}
			// Release the previous storage cap only after Argo has installed its replacement.
			quota := M{"hard": M{"count/deployments.apps": "8", "count/ingresses.networking.k8s.io": "12", "count/clusters.postgresql.cnpg.io": "3", "pods": "25", "limits.ephemeral-storage": "8Gi"}}
			if err := kubecli.Apply(manifests.Object("v1", "ResourceQuota", ns, "sandbox", quota)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a repositoryAdmin) projectReaders(name string) error {
	path := "/orgs/" + name + "/teams"
	var teams []struct {
		Name, Permission string
		All              bool              `json:"includes_all_repositories"`
		Create           bool              `json:"can_create_org_repo"`
		Units            map[string]string `json:"units_map"`
	}
	for attempt := 0; attempt < 2; attempt++ {
		teams = nil // Avoid reusing nested permission maps from the previous response.
		if err := a.Call("GET", path+"?limit=50", nil, &teams); err != nil {
			return err
		}
		for _, t := range teams {
			if t.Name != "project-readers" {
				continue
			}
			if !t.All || t.Create || t.Permission != "read" || len(t.Units) != 2 || t.Units["repo.code"] != "read" || t.Units["repo.actions"] != "read" {
				return fmt.Errorf("unexpected project-readers permissions in %s", name)
			}
			return nil
		}
		if attempt == 0 {
			if err := a.Call("POST", path, M{"name": "project-readers", "permission": "read", "units": []string{"repo.code", "repo.actions"}, "includes_all_repositories": true}, nil); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("missing project-readers in %s", name)
}

func configureTenants(a repositoryAdmin, extra string) ([]string, error) {
	path := dir + "/tenants"
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	names := strings.Fields(string(raw))
	if len(names) == 0 {
		names = []string{"acme"}
	}
	if extra != "" {
		if !label.MatchString(extra) || extra == "qlab" || extra == "administrators" || strings.HasSuffix(extra, "-admins") {
			return nil, errors.New("invalid or reserved tenant name")
		}
		exists := false
		for _, n := range names {
			if n == extra {
				exists = true
			}
		}
		if !exists {
			if err := a.Call("GET", "/orgs/"+extra, nil, nil); err != notFound {
				return nil, errors.New("cannot adopt existing organization")
			}
			names = append(names, extra)
		}
	}
	sort.Strings(names)
	if err = state.Save(path, []byte(strings.Join(names, " ")+"\n")); err != nil {
		return nil, err
	}
	mapping, err := tenants.Roles(names)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if _, err = a.org(name, "members", tenantRepos); err != nil {
			return nil, err
		}
		if err = a.projectReaders(name); err != nil {
			return nil, err
		}
	}
	b, err := json.Marshal(mapping)
	if err != nil {
		return nil, err
	}
	_, err = kubecli.Run(nil, "-n", "qlab-git", "exec", "deploy/forgejo", "-c", "forgejo", "--", "sh", "-ec", `
 id=$(forgejo admin auth list | awk '$2=="authelia" {print $1}')
 test -n "$id"
 forgejo admin auth update-oauth --id "$id" --group-team-map "$1" --group-team-map-removal`, "sh", string(b))
	if err != nil {
		return nil, fmt.Errorf("OIDC teams: %w", err)
	}
	return names, nil
}
