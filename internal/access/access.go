package access

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"text/template"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/util/validation"
)

//go:embed stack.yaml
var stack string

//go:embed config.yaml
var config string

type route struct {
	Name, Namespace, Host string
	Port                  int
}
type state struct {
	GrafanaClient, GrafanaDigest                           string
	AdministratorHash                                      string `json:",omitempty"`
	Domain, Session, Encryption, Hmac, Key, Client, Digest string
	CA                                                     []byte
	Certs                                                  map[string]map[string][]byte
}

const stateFile = "/etc/qlab/access.json"

func (s state) DomainRegex() string { return regexp.QuoteMeta(s.Domain) }

func private(k *rsa.PrivateKey) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
}

func (s *state) grafanaOIDC() error {
	if s.GrafanaClient != "" && s.GrafanaDigest != "" {
		return nil
	}
	s.GrafanaClient = rand.Text() + rand.Text()
	h, err := bcrypt.GenerateFromPassword([]byte(s.GrafanaClient), 12)
	if err != nil {
		return err
	}
	s.GrafanaDigest = strings.Replace(string(h), "$2a$", "$2b$", 1)
	return nil
}

func generate(domain string, routes []route) (state, error) {
	token := func() string { return rand.Text() + rand.Text() }
	s := state{Domain: domain, Client: token(), Session: token(), Encryption: token(), Hmac: token(), Certs: map[string]map[string][]byte{}}
	h, err := bcrypt.GenerateFromPassword([]byte(s.Client), 12)
	if err != nil {
		return s, err
	}
	if err = s.grafanaOIDC(); err != nil {
		return s, err
	}
	s.Digest = strings.Replace(string(h), "$2a$", "$2b$", 1)
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return s, err
	}
	s.Key = "          " + strings.ReplaceAll(strings.TrimSpace(string(private(key))), "\n", "\n          ")
	ca, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return s, err
	}
	now := time.Now()
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "QLab " + domain}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(2, 0, 0), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, root, root, &ca.PublicKey, ca)
	if err != nil {
		return s, err
	}
	s.CA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	for i, r := range routes {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return s, err
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(int64(i + 2)), DNSNames: []string{r.Host}, NotBefore: root.NotBefore, NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		if r.Name == "authelia" {
			cert.DNSNames = append(cert.DNSNames, "apps."+domain)
		}
		b, err := x509.CreateCertificate(rand.Reader, cert, root, &k.PublicKey, ca)
		if err != nil {
			return s, err
		}
		s.Certs[r.Namespace] = map[string][]byte{"tls.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: b}), "tls.key": private(k)}
	}
	return s, nil
}

func load(domain string, routes []route) (state, error) {
	var s state
	b, err := os.ReadFile(stateFile)
	if os.IsNotExist(err) {
		// Never rotate an existing installation when local state is lost.
		for _, r := range routes {
			out, err := kubectl(nil, "get", "ns", r.Namespace, "--ignore-not-found", "-o", "name")
			if err != nil {
				return s, err
			}
			if len(out) > 0 {
				return s, fmt.Errorf("existing %s: restore %s", r.Namespace, stateFile)
			}
		}
		s, err = generate(domain, routes)
		if err != nil {
			return s, err
		}
		s.AdministratorHash, err = initialPassword("/etc/qlab")
		if err != nil {
			return s, err
		}
		f, err := os.CreateTemp("/etc/qlab", ".access-*")
		if err != nil {
			return s, err
		}
		defer os.Remove(f.Name())
		err = json.NewEncoder(f).Encode(s)
		closeErr := f.Close()
		if err != nil {
			return s, err
		}
		if closeErr != nil {
			return s, closeErr
		}
		return s, os.Link(f.Name(), stateFile)
	}
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	if s.Domain != domain || s.Client == "" || len(s.Certs) != 2 {
		return s, errors.New("access state or domain mismatch")
	}
	if s.GrafanaClient == "" || s.GrafanaDigest == "" {
		if err = s.grafanaOIDC(); err != nil {
			return s, err
		}
		f, err := os.CreateTemp("/etc/qlab", ".oidc-*")
		if err != nil {
			return s, err
		}
		defer os.Remove(f.Name())
		err = json.NewEncoder(f).Encode(s)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return s, err
		}
		if err = os.Rename(f.Name(), stateFile); err != nil {
			return s, err
		}
	}
	return s, nil
}

func kubectl(input []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("/usr/local/bin/k3s", append([]string{"kubectl"}, args...)...)
	cmd.Stdin = bytes.NewReader(input)
	if input == nil || !bytes.Contains(input, []byte(`"kind":"Secret"`)) {
		cmd.Stderr = os.Stderr
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("kubectl %s: %w", args[0], err)
	}
	return out, nil
}
func apply(data []byte) error {
	out, err := kubectl(data, "apply", "--server-side", "--field-manager=qlab-access", "-f", "-")
	fmt.Print(string(out))
	return err
}
func object(kind, name, ns string, data map[string][]byte, typ string) error {
	obj := map[string]any{"apiVersion": "v1", "kind": kind, "metadata": map[string]string{"name": name, "namespace": ns}}
	if data != nil {
		if kind == "ConfigMap" {
			obj["binaryData"] = data
		} else {
			obj["data"] = data
			obj["type"] = typ
		}
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	return apply(b)
}
func render(source string, v any) ([]byte, error) {
	var b bytes.Buffer
	t, err := template.New("config").Option("missingkey=error").Parse(source)
	if err != nil {
		return nil, err
	}
	err = t.Execute(&b, v)
	return b.Bytes(), err
}
func validate(users []byte) error {
	var doc struct {
		Users map[string]struct{ Password string }
	}
	if yaml.Unmarshal(users, &doc) != nil || len(doc.Users) == 0 {
		return errors.New("expected users mapping")
	}
	for _, u := range doc.Users {
		if !strings.HasPrefix(u.Password, "$argon2id$") {
			return errors.New("use Argon2id hashes in users.yaml")
		}
	}
	return nil
}
func ValidateDomain(domain string) error {
	if !strings.Contains(domain, ".") || len(validation.IsDNS1123Subdomain("auth."+domain)) != 0 {
		return errors.New("invalid DNS domain")
	}
	return nil
}

// Forgejo renders this fragment in the desktop and mobile navigation.
func forgejoLinks(domain string) []byte {
	return []byte(`{{if .IsSigned}}<a class="item" href="https://envs.self.` + domain + `/" target="_blank" rel="noopener noreferrer">Environments &amp; Secrets</a>{{end}}`)
}

func Apply(domain, path string) error {
	if err := ValidateDomain(domain); err != nil {
		return err
	}
	var users []byte
	var err error
	if path != "" {
		users, err = os.ReadFile(path)
		if err != nil {
			return err
		}
		if err = validate(users); err != nil {
			return err
		}
	}
	routes := []route{{"authelia", "qlab-auth", "auth." + domain, 9091}, {"forgejo", "qlab-git", "git." + domain, 3000}}
	for _, dep := range []struct{ ns, name string }{{"qlab-system", "cnpg"}, {"kube-system", "traefik"}} {
		if _, err = kubectl(nil, "-n", dep.ns, "rollout", "status", "deployment/"+dep.name, "--timeout=3m"); err != nil {
			return err
		}
	}
	ip, err := kubectl(nil, "-n", "kube-system", "get", "svc", "traefik", "-o", "jsonpath={.spec.clusterIP}")
	if err != nil {
		return err
	}
	s, err := load(domain, routes)
	if err != nil {
		return err
	}
	_, managedErr := os.Stat("/etc/qlab/gitops/enabled")
	if managedErr == nil && path != "" {
		return errors.New("users managed by Argo CD: edit qlab/users in Forgejo")
	}
	users, err = s.userDatabase(users)
	if err != nil {
		return err
	}
	if err = os.WriteFile("/etc/qlab/access-ca.crt", s.CA, 0644); err != nil {
		return err
	}
	for _, r := range routes {
		if err = object("Namespace", r.Namespace, "", nil, ""); err != nil {
			return err
		}
		if err = object("Secret", "ingress-tls", r.Namespace, s.Certs[r.Namespace], "kubernetes.io/tls"); err != nil {
			return err
		}
	}
	conf, err := render(config, s)
	if err != nil {
		return err
	}
	if err = object("Secret", "authelia-config", "qlab-auth", map[string][]byte{"configuration.yml": conf}, "Opaque"); err != nil {
		return err
	}
	if managedErr != nil {
		if err = object("Secret", "authelia-users", "qlab-auth", map[string][]byte{"users.yaml": users}, "Opaque"); err != nil {
			return err
		}
	} else {
		users = nil
	}
	if err = object("Secret", "forgejo-oidc", "qlab-git", map[string][]byte{"client": []byte(s.Client)}, "Opaque"); err != nil {
		return err
	}
	if err = object("ConfigMap", "auth-ca", "qlab-git", map[string][]byte{"ca.crt": s.CA}, ""); err != nil {
		return err
	}
	links := forgejoLinks(domain)
	if err = object("ConfigMap", "forgejo-navigation", "qlab-git", map[string][]byte{"extra_links.tmpl": links}, ""); err != nil {
		return err
	}
	b, err := render(stack, map[string]any{"NavigationHash": fmt.Sprintf("%x", sha256.Sum256(links)), "Domain": domain, "Routes": routes, "Traefik": string(ip), "Hash": fmt.Sprintf("%x", sha256.Sum256(append(conf, users...)))})
	if err != nil {
		return err
	}
	if err = apply(b); err != nil {
		return err
	}
	for _, r := range routes {
		if _, err = kubectl(nil, "-n", r.Namespace, "rollout", "status", "deployment/"+r.Name, "--timeout=6m"); err != nil {
			return err
		}
	}
	if s.AdministratorHash != "" {
		if err = seedAvatar(domain); err != nil {
			return fmt.Errorf("seed administrator avatar: %w", err)
		}
	}
	_, err = kubectl(nil, "-n", "qlab-git", "exec", "deploy/forgejo", "-c", "forgejo", "--", "sh", "-ec", `
 users=$(forgejo admin user list)
 if ! echo "$users" | grep -Eq "^[0-9]+"; then
 forgejo admin user create --username qlab-reserved --email reserved@localhost.invalid --random-password --random-password-length 48 --admin >/dev/null
 fi
 list=$(forgejo admin auth list)
 if ! echo "$list" | grep -qw authelia; then
 forgejo admin auth add-oauth --name authelia --provider openidConnect --key forgejo --secret "$(cat /oauth/client)" --auto-discover-url "$1" --scopes "email profile groups" --group-claim-name groups --admin-group forgejo-admins
 fi`, "sh", "https://auth."+domain+"/.well-known/openid-configuration")
	if err == nil && s.AdministratorHash != "" {
		fmt.Printf("Administrator: https://git.%s/user/oauth2/authelia (login: administrator)\n", domain)
		if _, statErr := os.Stat("/etc/qlab/administrator.password"); statErr == nil {
			fmt.Println("Initial password: sudo cat /etc/qlab/administrator.password")
		}
	}
	return err
}
