package identity

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/config"
)

const Bot = "qlab-automation"

type User struct {
	Display  string   `yaml:"displayname"`
	Email    string   `yaml:"email"`
	Password string   `yaml:"password"`
	Groups   []string `yaml:"groups"`
	Disabled bool     `yaml:"disabled,omitempty"`
}
type Directory struct{ Users map[string]User }

var Login = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,38}$`)

func ValidHash(h string) bool {
	p := strings.Split(h, "$")
	if len(p) != 6 || p[0] != "" || p[1] != "argon2id" || p[2] != "v=19" || p[3] != "m=65536,t=3,p=2" {
		return false
	}
	a, e := base64.RawStdEncoding.DecodeString(p[4])
	b, f := base64.RawStdEncoding.DecodeString(p[5])
	return e == nil && f == nil && len(a) == 16 && len(b) == 32
}
func Merge(data []byte, admin User) (Directory, error) {
	var d Directory
	if err := config.Decode(data, &d); err != nil || d.Users == nil {
		return d, errors.New("expected users mapping")
	}
	emails := map[string]bool{strings.ToLower(admin.Email): true}
	for name, u := range d.Users {
		a, err := mail.ParseAddress(u.Email)
		if !Login.MatchString(name) || name == "administrator" || name == "qlab-reserved" || name == Bot || strings.HasPrefix(name, "qlpull-") || strings.Contains(name, "..") || err != nil || a.Address != u.Email || emails[strings.ToLower(u.Email)] || strings.TrimSpace(u.Display) == "" || !ValidHash(u.Password) {
			return d, errors.New("invalid login, email, displayname or Argon2id hash in users.yaml")
		}
		emails[strings.ToLower(u.Email)] = true
		for _, g := range u.Groups {
			if !Login.MatchString(g) || g == "forgejo-admins" {
				return d, errors.New("invalid or reserved group")
			}
		}
	}
	d.Users["administrator"] = admin
	return d, nil
}

type Grants struct {
	Users map[string]struct{ Roles []string }
}

func ParseGrants(data []byte) (Grants, error) {
	var g Grants
	if len(data) > 65536 || config.Decode(data, &g) != nil || g.Users == nil {
		return g, errors.New("expected users mapping in access/users.yaml")
	}
	for name, u := range g.Users {
		if !Login.MatchString(name) || strings.Contains(name, "..") || name == Bot || len(u.Roles) == 0 {
			return g, errors.New("invalid login or missing roles")
		}
		for i, r := range u.Roles {
			switch r {
			case "deployments", "network", "publications", "envs", "databases", "grafana-read", "grafana-admin", "domains":
			default:
				return g, fmt.Errorf("unknown tenant role %q", r)
			}
			if slices.Contains(u.Roles[:i], r) {
				return g, errors.New("duplicate role")
			}
		}
	}
	return g, nil
}

func (d Directory) Active(name, group string) bool {
	u, ok := d.Users[name]
	return ok && !u.Disabled && (name == "administrator" || slices.Contains(u.Groups, group))
}
