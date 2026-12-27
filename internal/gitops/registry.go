package gitops

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/state"
	"k8s.io/apimachinery/pkg/util/validation"
)

const pullSecret = "qlab-registry"

func registryImage(domain, tenant, image string) (bool, error) {
	host, path, _ := strings.Cut(image, "/")
	local := "git." + domain
	if !strings.EqualFold(strings.TrimRight(host, "."), local) {
		return false, nil
	}
	name, _, _ := strings.Cut(path, ":")
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false, errors.New("invalid registry path")
		}
	}
	if host != local || !strings.HasPrefix(path, tenant+"/") {
		return false, errors.New("registry image must belong to " + local + "/" + tenant)
	}
	return true, nil
}

func hostsEntry(raw []byte, host, ip string) ([]byte, error) {
	const marker = "# qlab-forgejo-registry"
	var out []string
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if strings.HasSuffix(line, marker) {
			continue
		}
		names, _, _ := strings.Cut(line, "#")
		parts := strings.Fields(names)
		for i, part := range parts {
			if i > 0 && strings.EqualFold(strings.TrimSuffix(part, "."), host) {
				if parts[0] != ip {
					return nil, fmt.Errorf("conflicting hosts entry for %s", host)
				}
				return raw, nil
			}
		}
		out = append(out, line)
	}
	return []byte(strings.Join(append(out, ip+" "+host+" "+marker), "\n") + "\n"), nil
}
func registryFile(path, contents string) error {
	data, err := os.ReadFile(path)
	if err == nil {
		if bytes.Equal(data, []byte(contents)) {
			return nil
		}
		if !bytes.HasPrefix(data, []byte("# managed by qlab registry\n")) {
			return fmt.Errorf("unmanaged %s, refusing to overwrite", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return state.Save(path, []byte(contents))
}

// The node reaches Traefik over its service address. Trust this CA only for
// the local registry. Containerd watches certs.d, K3s regenerates it on boot.
func registryNode(host string) error {
	raw, err := os.ReadFile(dir + "/traefik")
	if err != nil {
		return err
	}
	ip := string(raw)
	if net.ParseIP(ip) == nil || len(validation.IsDNS1123Subdomain(host)) > 0 {
		return errors.New("invalid registry address")
	}
	for _, path := range []string{"/etc/hosts", "/etc/cloud/templates/hosts.debian.tmpl"} {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) && path != "/etc/hosts" {
			continue
		}
		if err != nil {
			return err
		}
		updated, err := hostsEntry(data, host, ip)
		if err != nil {
			return err
		}
		if !bytes.Equal(data, updated) {
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("unsupported %s", path)
			}
			if err = os.WriteFile(path, updated, info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	const ca = "/etc/qlab/access-ca.crt"
	const header = "# managed by qlab registry\n"
	yaml := fmt.Sprintf("configs:\n  %q:\n    tls:\n      ca_file: %s\n", host, ca)
	if err = registryFile("/etc/rancher/k3s/registries.yaml", header+yaml); err != nil {
		return err
	}
	path := filepath.Join("/var/lib/rancher/k3s/agent/etc/containerd/certs.d", host)
	if err = os.MkdirAll(path, 0755); err != nil {
		return err
	}
	file := filepath.Join(path, "hosts.toml")
	existing, err := os.ReadFile(file)
	if err == nil && strings.Contains(string(existing), ca) && !strings.Contains(string(existing), "skip_verify = true") {
		return nil
	}
	return registryFile(file, header+fmt.Sprintf("server = \"https://%s\"\n[host.\"https://%s\"]\n  capabilities = [\"pull\", \"resolve\"]\n  ca = %q\n", host, host, ca))
}

func (a api) registry(tenant string) error {
	org := "/orgs/" + tenant
	var info struct{ Visibility string }
	if err := a.call("GET", org, nil, &info); err != nil {
		return err
	}
	if info.Visibility != "private" {
		if err := a.call("PATCH", org, M{"visibility": "private"}, &info); err != nil {
			return err
		}
		if info.Visibility != "private" {
			return errors.New("registry requires private tenant organization")
		}
	}
	const name = "registry-readers"
	var teams []struct {
		ID               int
		Name, Permission string
	}
	if err := a.call("GET", org+"/teams?limit=50", nil, &teams); err != nil {
		return err
	}
	var team struct {
		ID               int
		Name, Permission string
	}
	for _, t := range teams {
		if t.Name == name {
			team = t
		}
	}
	if team.ID == 0 {
		if err := a.call("POST", org+"/teams", M{"name": name, "permission": "read", "units": []string{"repo.packages"}}, &team); err != nil {
			return err
		}
	}
	if team.Permission != "read" || team.ID == 0 {
		return errors.New("expected read-only registry team")
	}
	user := "qlpull-" + tenant
	path := dir + "/registry-" + tenant
	token, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		// Never mint a credential for an account pre-existing outside bootstrap.
		if err = a.call("GET", "/users/"+user, nil, nil); err != notFound {
			return fmt.Errorf("registry account conflict for %s", user)
		}
		if _, err = cli("create", "--username", user, "--email", user+"@qlab.invalid", "--random-password", "--random-password-length", "48", "--must-change-password=false", "--restricted"); err != nil {
			return err
		}
		token, err = cli("generate-access-token", "--username", user, "--token-name", "pull-"+rand.Text(), "--scopes", "read:package", "--raw")
		if err != nil {
			return err
		}
		if err = state.Save(path, token); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err = a.call("PUT", fmt.Sprintf("/teams/%d/members/%s", team.ID, user), nil, nil); err != nil {
		return err
	}
	host := strings.TrimPrefix(a.url, "https://")
	auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + strings.TrimSpace(string(token))))
	data, err := json.Marshal(M{"auths": M{host + "/" + tenant: M{"auth": auth}}})
	if err != nil {
		return err
	}
	return kubecli.Apply(M{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/dockerconfigjson", "metadata": M{"name": pullSecret, "namespace": "tenant-" + tenant}, "data": map[string][]byte{".dockerconfigjson": data}})
}
