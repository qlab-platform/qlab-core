package registry

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/qlab-platform/qlab-core/internal/state"
)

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
func ConfigureNode(host, dir string) error {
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
