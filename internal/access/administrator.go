package access

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Persist the initial password before publishing access.json. A retry after
// interruption uses the same password. Only its hash is needed afterwards.
func initialPassword(dir string) (string, error) {
	path := filepath.Join(dir, "administrator.password")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		f, err := os.CreateTemp(dir, ".admin-*")
		if err != nil {
			return "", err
		}
		defer os.Remove(f.Name())
		password := rand.Text()
		_, err = f.WriteString(password + "\n")
		closeErr := f.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", closeErr
		}
		if err = os.Link(f.Name(), path); err != nil {
			return "", err
		}
		return passwordHash([]byte(password)), nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode() != 0600 {
		return "", errors.New("expected private administrator.password with mode 0600")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	password := strings.TrimSpace(string(data))
	if len(password) < 26 {
		return "", errors.New("invalid administrator.password")
	}
	return passwordHash([]byte(password)), nil
}

// Keep the last applied users when no replacement was supplied.
func (s state) userDatabase(input []byte) ([]byte, error) {
	if len(input) == 0 {
		out, err := kubectl(nil, "-n", "qlab-auth", "get", "secret", "authelia-users", "--ignore-not-found", "-o", "jsonpath={.data.users\\.yaml}")
		if err != nil {
			return nil, err
		}
		if len(out) > 0 {
			data, err := base64.StdEncoding.DecodeString(string(out))
			if err != nil {
				return nil, err
			}
			if err = validate(data); err != nil {
				return nil, err
			}
			return data, nil
		}
		if s.AdministratorHash == "" {
			return nil, errors.New("existing installation requires users.yaml")
		}
	}
	return s.mergeUsers(input)
}

func (s state) mergeUsers(input []byte) ([]byte, error) {
	if s.AdministratorHash == "" {
		return input, nil
	}
	doc := struct{ Users map[string]map[string]any }{Users: make(map[string]map[string]any)}
	if len(input) != 0 {
		if err := yaml.Unmarshal(input, &doc); err != nil {
			return nil, errors.New("invalid user database")
		}
	}
	email := "administrator@" + s.Domain
	for name, u := range doc.Users {
		existing, _ := u["email"].(string)
		if strings.EqualFold(name, "administrator") || strings.EqualFold(existing, email) {
			return nil, errors.New("administrator login and email reserved by bootstrap")
		}
	}
	doc.Users["administrator"] = map[string]any{"displayname": "Administrator", "email": email, "password": s.AdministratorHash, "groups": []string{"forgejo-admins"}}
	return yaml.Marshal(doc)
}
