package gitops

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"net/mail"
	"os"
	"regexp"
	"strings"
)

type User struct {
	Display  string   `yaml:"displayname"`
	Email    string   `yaml:"email"`
	Password string   `yaml:"password"`
	Groups   []string `yaml:"groups"`
	Disabled bool     `yaml:"disabled,omitempty"`
}
type Directory struct{ Users map[string]User }

var login = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,38}$`)

func decode(b []byte, v any) error {
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid or duplicate YAML fields")
	}
	return nil
}
func validHash(h string) bool {
	p := strings.Split(h, "$")
	if len(p) != 6 || p[0] != "" || p[1] != "argon2id" || p[2] != "v=19" || p[3] != "m=65536,t=3,p=2" {
		return false
	}
	a, e := base64.RawStdEncoding.DecodeString(p[4])
	b, f := base64.RawStdEncoding.DecodeString(p[5])
	return e == nil && f == nil && len(a) == 16 && len(b) == 32
}
func merge(data []byte, admin User) (Directory, error) {
	var d Directory
	if err := decode(data, &d); err != nil || d.Users == nil {
		return d, errors.New("expected users mapping")
	}
	emails := map[string]bool{strings.ToLower(admin.Email): true}
	for name, u := range d.Users {
		a, err := mail.ParseAddress(u.Email)
		if !login.MatchString(name) || name == "administrator" || name == "qlab-reserved" || name == bot || strings.HasPrefix(name, "qlpull-") || strings.Contains(name, "..") || err != nil || a.Address != u.Email || emails[strings.ToLower(u.Email)] || strings.TrimSpace(u.Display) == "" || !validHash(u.Password) {
			return d, errors.New("invalid login, email, displayname or Argon2id hash in users.yaml")
		}
		emails[strings.ToLower(u.Email)] = true
		for _, g := range u.Groups {
			if !login.MatchString(g) || g == "forgejo-admins" {
				return d, errors.New("invalid or reserved group")
			}
		}
	}
	d.Users["administrator"] = admin
	return d, nil
}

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
	if err != nil || decode(seed, &admin) != nil || admin.Password == "" {
		return errors.New("missing administrator seed")
	}
	d, err := merge(b, admin)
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
