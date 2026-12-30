package environments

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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"filippo.io/age"
	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
	"gopkg.in/yaml.v3"
)

type M = map[string]any
type Variables map[string]string

var envKey = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")

const scopeKey = "QLAB_SECRET_SCOPE"
const SopsBin = "/opt/qlab/sops"

func Parse(data []byte) (Variables, error) {
	v := Variables{}
	if data == nil {
		return v, nil
	}
	if len(data) > 65536 || config.Decode(data, &v) != nil || v == nil {
		return nil, errors.New("expected flat YAML up to 64 KiB")
	}
	return v, v.Check()
}
func (v Variables) Check() error {
	for k, x := range v {
		if !envKey.MatchString(k) || k == "PORT" || k == "sops" || k == scopeKey || strings.HasSuffix(k, "_unencrypted") || strings.ContainsRune(x, 0) {
			return errors.New("invalid or reserved environment key/value")
		}
	}
	return nil
}
func SecretName(app string, raw []byte) string {
	return fmt.Sprintf("env-%s-%.10x", app, sha256.Sum256(raw))
}

func Inject(root *os.Root, app string, deploy M) error {
	raw, found, err := unstructured.NestedFieldNoCopy(deploy, "spec", "template", "spec", "containers")
	containers, ok := raw.([]any)
	if err != nil || !found || !ok {
		return errors.New("missing deployment containers")
	}
	var c M
	for _, item := range containers {
		candidate, _ := item.(M)
		if candidate["name"] == "app" {
			c = candidate
			break
		}
	}
	ports, _ := c["ports"].([]any)
	var httpPort int64
	for _, item := range ports {
		port, _ := item.(M)
		if port["name"] == "http" {
			httpPort, _ = port["containerPort"].(int64)
			break
		}
	}
	if httpPort < 1 || httpPort > 65535 {
		return errors.New("missing application HTTP port")
	}
	c["env"] = []M{{"name": "PORT", "value": strconv.FormatInt(httpPort, 10)}}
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
			v, err := Parse(raw)
			if err != nil {
				return err
			}
			// Kubernetes expands $(NAME) in env.value. Escape dollars for literal input.
			for _, k := range slices.Sorted(maps.Keys(v)) {
				c["env"] = append(c["env"].([]M), M{"name": k, "value": strings.ReplaceAll(v[k], "$", "$$")})
			}
		} else {
			refs = append(refs, M{"secretRef": M{"name": SecretName(app, raw)}})
		}
	}
	if len(refs) > 0 {
		c["envFrom"] = refs
	}
	return nil
}

func KeyPath(tenant string) string {
	if d := os.Getenv("CREDENTIALS_DIRECTORY"); d != "" {
		return filepath.Join(d, "age-"+tenant)
	}
	return "/etc/qlab/gitops/age-" + tenant
}
func Identity(tenant string) (*age.X25519Identity, error) {
	if !endpoints.Name.MatchString(tenant) {
		return nil, errors.New("invalid tenant")
	}
	b, err := os.ReadFile(KeyPath(tenant))
	if err != nil {
		return nil, err
	}
	return age.ParseX25519Identity(strings.TrimSpace(string(b)))
}
func runSops(tenant string, input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, SopsBin, append(args, "--filename-override", "values.yaml")...)
	cmd.Env = []string{"SOPS_AGE_KEY_FILE=" + KeyPath(tenant), "HOME=/nonexistent"}
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	if err != nil || len(out) > 65536 {
		return nil, errors.New("SOPS failed or result exceeds 64 KiB")
	}
	return out, nil
}
func Seal(tenant, app string, v Variables) ([]byte, error) {
	id, err := Identity(tenant)
	if err != nil {
		return nil, err
	}
	if err = v.Check(); err != nil {
		return nil, err
	}
	private := Variables{scopeKey: tenant + "/" + app}
	for k, x := range v {
		private[k] = x
	}
	raw, err := yaml.Marshal(private)
	if err != nil {
		return nil, err
	}
	return runSops(tenant, raw, "encrypt", "--age", id.Recipient().String())
}
func Unseal(tenant, app string, raw []byte) (Variables, error) {
	if raw == nil {
		return Variables{}, nil
	}
	id, err := Identity(tenant)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Values Variables `yaml:",inline"`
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
	var v Variables
	if config.Decode(plain, &v) != nil || v[scopeKey] != tenant+"/"+app {
		return nil, invalid
	}
	delete(v, scopeKey)
	return v, v.Check()
}
