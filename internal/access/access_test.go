package access

import (
	"crypto/x509"
	"encoding/pem"
	"gopkg.in/yaml.v3"
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	routes := []route{{"authelia", "qlab-auth", "auth.qlab.test", 9091}, {"forgejo", "qlab-git", "git.qlab.test", 3000}}
	s, err := generate("qlab.test", routes)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(s.CA)
	for _, r := range routes {
		block, _ := pem.Decode(s.Certs[r.Namespace]["tls.crt"])
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: r.Host}); err != nil {
			t.Fatal(err)
		}
	}
	b, err := render(config, s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), s.Client) {
		t.Fatal("plaintext client secret in Authelia config")
	}
	var doc map[string]any
	if err = yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
}
func TestRejectPlaintext(t *testing.T) {
	for _, input := range []string{"users: {}", "users: {demo: {password: plaintext}}"} {
		if validate([]byte(input)) == nil {
			t.Fatal("accepted invalid file")
		}
	}
}
