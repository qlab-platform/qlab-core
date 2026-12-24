package gitops

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const bot = "qlab-automation"
const dir = "/etc/qlab/gitops"
const repo = "qlab/users"
const base = "/repos/" + repo

type M = map[string]any

func kube(data []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("/usr/local/bin/k3s", append([]string{"kubectl"}, args...)...)
	cmd.Stdin = bytes.NewReader(data)
	b, err := cmd.Output()
	if err != nil {
		if !bytes.Contains(data, []byte("Secret")) && !strings.Contains(strings.Join(args, " "), "token") {
			if e, ok := err.(*exec.ExitError); ok {
				fmt.Fprint(os.Stderr, string(e.Stderr))
			}
		}
		return nil, fmt.Errorf("kubectl %s failed: %w", args[0], err)
	}
	return b, nil
}
func cli(args ...string) ([]byte, error) {
	return kube(nil, append([]string{"-n", "qlab-git", "exec", "deploy/forgejo", "-c", "forgejo", "--", "forgejo", "admin", "user"}, args...)...)
}
func save(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	end := f.Close()
	if err != nil {
		return err
	}
	if end != nil {
		return end
	}
	return os.Rename(f.Name(), path)
}
func token(name, scopes string) (string, error) {
	path := dir + "/" + name
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		b, err = cli("generate-access-token", "--username", bot, "--token-name", name+"-"+rand.Text(), "--scopes", scopes, "--raw")
		if err == nil {
			err = save(path, b)
		}
	}
	return strings.TrimSpace(string(b)), err
}

type api struct {
	url, key string
	client   *http.Client
}

func connect() (api, error) {
	var s struct{ Domain string }
	b, err := os.ReadFile("/etc/qlab/access.json")
	if err != nil || json.Unmarshal(b, &s) != nil || s.Domain == "" {
		return api{}, errors.New("install access first")
	}
	ca, err := os.ReadFile("/etc/qlab/access-ca.crt")
	pool := x509.NewCertPool()
	if err != nil || !pool.AppendCertsFromPEM(ca) {
		return api{}, errors.New("invalid CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:443")
	}}
	c := &http.Client{Transport: transport, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	key, err := token("owner", "write:organization,write:repository,read:user,write:issue")
	return api{"https://git." + s.Domain, key, c}, err
}

var notFound = errors.New("not found")

func (a api) call(method, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, a.url+"/api/v1"+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "token "+a.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return notFound
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("Forgejo %s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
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
