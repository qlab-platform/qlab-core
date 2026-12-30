package gitops

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/registry"
	"github.com/qlab-platform/qlab-core/internal/state"
)

func (a repositoryAdmin) registry(tenant string) error {
	org := "/orgs/" + tenant
	var info struct{ Visibility string }
	if err := a.Call("GET", org, nil, &info); err != nil {
		return err
	}
	if info.Visibility != "private" {
		if err := a.Call("PATCH", org, M{"visibility": "private"}, &info); err != nil {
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
	if err := a.Call("GET", org+"/teams?limit=50", nil, &teams); err != nil {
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
		if err := a.Call("POST", org+"/teams", M{"name": name, "permission": "read", "units": []string{"repo.packages"}}, &team); err != nil {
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
		if err = a.Call("GET", "/users/"+user, nil, nil); err != notFound {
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
	if err = a.Call("PUT", fmt.Sprintf("/teams/%d/members/%s", team.ID, user), nil, nil); err != nil {
		return err
	}
	host := strings.TrimPrefix(a.URL, "https://")
	auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + strings.TrimSpace(string(token))))
	data, err := json.Marshal(M{"auths": M{host + "/" + tenant: M{"auth": auth}}})
	if err != nil {
		return err
	}
	return kubecli.Apply(M{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/dockerconfigjson", "metadata": M{"name": registry.PullSecret, "namespace": "tenant-" + tenant}, "data": map[string][]byte{".dockerconfigjson": data}})
}
