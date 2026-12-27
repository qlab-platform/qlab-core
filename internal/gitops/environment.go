package gitops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/qlab-platform/qlab-core/internal/config"
	"gopkg.in/yaml.v3"
)

type variables map[string]string

var envKey = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")

const scopeKey = "QLAB_SECRET_SCOPE"
const sopsBin = "/opt/qlab/sops"

func parseVariables(data []byte) (variables, error) {
	v := variables{}
	if data == nil {
		return v, nil
	}
	if len(data) > 65536 || config.Decode(data, &v) != nil || v == nil {
		return nil, errors.New("expected flat YAML up to 64 KiB")
	}
	return v, v.check()
}
func (v variables) check() error {
	for k, x := range v {
		if !envKey.MatchString(k) || k == "PORT" || k == "sops" || k == scopeKey || strings.HasSuffix(k, "_unencrypted") || strings.ContainsRune(x, 0) {
			return errors.New("invalid or reserved environment key/value")
		}
	}
	return nil
}
func secretName(app string, raw []byte) string {
	return fmt.Sprintf("env-%s-%.10x", app, sha256.Sum256(raw))
}

func injectEnv(root *os.Root, app string, deploy M) error {
	template := deploy["spec"].(M)["template"].(M)
	c := template["spec"].(M)["containers"].([]M)[0]
	c["env"] = []M{{"name": "PORT", "value": strconv.Itoa(c["ports"].([]M)[0]["containerPort"].(int))}}
	var refs []M
	for _, folder := range []string{"envs", "secrets"} {
		path := folder + "/" + app + ".yaml"
		info, err := root.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
			return errors.New("invalid environment file")
		}
		raw, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		if folder == "envs" {
			v, err := parseVariables(raw)
			if err != nil {
				return err
			}
			// Kubernetes expands $(NAME) in env.value. Escape dollars for literal input.
			for _, k := range slices.Sorted(maps.Keys(v)) {
				c["env"] = append(c["env"].([]M), M{"name": k, "value": strings.ReplaceAll(v[k], "$", "$$")})
			}
		} else {
			refs = append(refs, M{"secretRef": M{"name": secretName(app, raw)}})
		}
	}
	if len(refs) > 0 {
		c["envFrom"] = refs
	}
	return nil
}

func keyPath(tenant string) string {
	if d := os.Getenv("CREDENTIALS_DIRECTORY"); d != "" {
		return filepath.Join(d, "age-"+tenant)
	}
	return dir + "/age-" + tenant
}
func ageIdentity(tenant string) (*age.X25519Identity, error) {
	if !label.MatchString(tenant) {
		return nil, errors.New("invalid tenant")
	}
	b, err := os.ReadFile(keyPath(tenant))
	if err != nil {
		return nil, err
	}
	return age.ParseX25519Identity(strings.TrimSpace(string(b)))
}
func runSops(tenant string, input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sopsBin, append(args, "--filename-override", "values.yaml")...)
	cmd.Env = []string{"SOPS_AGE_KEY_FILE=" + keyPath(tenant), "HOME=/nonexistent"}
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	if err != nil || len(out) > 65536 {
		return nil, errors.New("SOPS failed or result exceeds 64 KiB")
	}
	return out, nil
}
func seal(tenant, app string, v variables) ([]byte, error) {
	id, err := ageIdentity(tenant)
	if err != nil {
		return nil, err
	}
	if err = v.check(); err != nil {
		return nil, err
	}
	private := variables{scopeKey: tenant + "/" + app}
	for k, x := range v {
		private[k] = x
	}
	raw, err := yaml.Marshal(private)
	if err != nil {
		return nil, err
	}
	return runSops(tenant, raw, "encrypt", "--age", id.Recipient().String())
}
func unseal(tenant, app string, raw []byte) (variables, error) {
	if raw == nil {
		return variables{}, nil
	}
	id, err := ageIdentity(tenant)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Values variables `yaml:",inline"`
		Sops   struct {
			Age                        []struct{ Recipient, Enc string }
			Lastmodified, Mac, Version string
			Suffix                     string `yaml:"unencrypted_suffix"`
		}
	}
	invalid := errors.New("invalid SOPS envelope, recipient or scope")
	if len(raw) > 65536 || config.Decode(raw, &doc) != nil || len(doc.Sops.Age) != 1 || doc.Sops.Age[0].Recipient != id.Recipient().String() || doc.Sops.Suffix != "_unencrypted" {
		return nil, invalid
	}
	for _, x := range doc.Values {
		if x != "" && !strings.HasPrefix(x, "ENC[AES256_GCM,") {
			return nil, invalid
		}
	}
	// Re-encode the allowlisted metadata before invoking SOPS on a PR.
	clean, err := yaml.Marshal(doc)
	if err != nil {
		return nil, invalid
	}
	plain, err := runSops(tenant, clean, "decrypt")
	if err != nil {
		return nil, err
	}
	var v variables
	if config.Decode(plain, &v) != nil || v[scopeKey] != tenant+"/"+app {
		return nil, invalid
	}
	delete(v, scopeKey)
	return v, v.check()
}

func (a api) snapshot(tenant string) (string, tree, error) {
	path := "/repos/" + tenant + "/deployments"
	var branch struct{ Commit struct{ ID string } }
	if err := a.call("GET", path+"/branches/main", nil, &branch); err != nil {
		return "", nil, err
	}
	files, err := a.tree(path, branch.Commit.ID)
	return branch.Commit.ID, files, err
}
func (a api) envFiles(tenant, app string, files tree) (variables, variables, error) {
	if !label.MatchString(app) || files["apps/"+app+".yaml"].SHA == "" {
		return nil, nil, errors.New("unknown app")
	}
	load := func(folder string) ([]byte, error) {
		f, ok := files[folder+"/"+app+".yaml"]
		if !ok {
			return nil, nil
		}
		return a.blob("/repos/"+tenant+"/deployments", f)
	}
	raw, err := load("envs")
	if err != nil {
		return nil, nil, err
	}
	v, err := parseVariables(raw)
	if err != nil {
		return nil, nil, err
	}
	raw, err = load("secrets")
	if err != nil {
		return nil, nil, err
	}
	s, err := unseal(tenant, app, raw)
	if err != nil {
		return nil, nil, err
	}
	for k := range s {
		if _, ok := v[k]; ok {
			return nil, nil, errors.New("duplicate variable and secret")
		}
	}
	return v, s, nil
}
