package gitops

import (
	"crypto/rand"
	"errors"
	"os"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/identity"
	"github.com/qlab-platform/qlab-core/internal/state"
)

const bot = identity.Bot
const dir = "/etc/qlab/gitops"
const repo = "qlab/users"
const base = "/repos/" + repo

type M = map[string]any

func cli(args ...string) ([]byte, error) {
	return kubecli.Run(nil, append([]string{"-n", "qlab-git", "exec", "deploy/forgejo", "-c", "forgejo", "--", "forgejo", "admin", "user"}, args...)...)
}
func token(name, scopes string) (string, error) {
	path := dir + "/" + name
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		b, err = cli("generate-access-token", "--username", bot, "--token-name", name+"-"+rand.Text(), "--scopes", scopes, "--raw")
		if err == nil {
			err = state.Save(path, b)
		}
	}
	return strings.TrimSpace(string(b)), err
}

type repositoryAdmin struct{ forgejo.Client }
type reviewer struct{ forgejo.Client }
type edgeStore struct{ forgejo.Client }

func connect() (repositoryAdmin, error) {
	ip, err := kubecli.Run(nil, "-n", "kube-system", "get", "svc", "traefik", "-o", "jsonpath={.spec.clusterIP}")
	if err != nil {
		return repositoryAdmin{}, err
	}
	if err = state.Save(dir+"/traefik", ip); err != nil {
		return repositoryAdmin{}, err
	}
	a, err := forgejo.New("/etc/qlab/access.json", "/etc/qlab/access-ca.crt", string(ip))
	if err != nil {
		return repositoryAdmin{a}, err
	}
	a.Token, err = token("owner", "write:organization,write:repository,read:user,write:issue")
	return repositoryAdmin{a}, err
}

func ensureBot() error {
	if _, err := os.Stat(dir + "/owner"); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	users, err := cli("list")
	if err != nil {
		return err
	}
	if strings.Contains(string(users), bot) {
		return errors.New("automation user exists without local credentials")
	}
	_, err = cli("create", "--username", bot, "--email", "automation@qlab.invalid", "--random-password", "--random-password-length", "48", "--must-change-password=false")
	return err
}

var notFound = forgejo.NotFound
