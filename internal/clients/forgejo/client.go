package forgejo

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

type Client struct {
	URL, Token string
	HTTP       *http.Client
}

func New(config, cert, ip string) (Client, error) {
	if net.ParseIP(ip) == nil {
		return Client{}, errors.New("invalid Traefik ClusterIP")
	}
	var s struct{ Domain string }
	b, err := os.ReadFile(config)
	if err != nil || json.Unmarshal(b, &s) != nil || s.Domain == "" {
		return Client{}, errors.New("install access first")
	}
	ca, err := os.ReadFile(cert)
	pool := x509.NewCertPool()
	if err != nil || !pool.AppendCertsFromPEM(ca) {
		return Client{}, errors.New("invalid CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(ip, "443"))
	}}
	c := &http.Client{Transport: transport, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return Client{URL: "https://git." + s.Domain, HTTP: c}, nil
}

var NotFound = errors.New("not found")

func (a Client) Call(method, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, a.URL+"/api/v1"+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "token "+a.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return NotFound
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("Forgejo %s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
