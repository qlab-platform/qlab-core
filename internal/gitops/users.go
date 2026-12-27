package gitops

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/identity"
	"gopkg.in/yaml.v3"
)

func generateUsers() error {
	info, err := os.Lstat("users.yaml")
	if err != nil || !info.Mode().IsRegular() || info.Size() > 500000 {
		return errors.New("expected regular users.yaml, at most 500 KB")
	}
	b, err := os.ReadFile("users.yaml")
	if err != nil {
		return err
	}
	var admin User
	seed, err := os.ReadFile("/seed/admin.yaml")
	if err != nil || config.Decode(seed, &admin) != nil || admin.Password == "" {
		return errors.New("missing administrator seed")
	}
	d, err := identity.Merge(b, admin)
	if err != nil {
		return err
	}

	out, err := yaml.Marshal(d)
	if err != nil {
		return err
	}
	if len(out) > 500000 {
		return fmt.Errorf("user directory too large")
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]string{"name": "authelia-users", "namespace": "qlab-auth"}, "type": "Opaque", "data": map[string][]byte{"users.yaml": out}})
}

type User = identity.User
type Directory = identity.Directory
