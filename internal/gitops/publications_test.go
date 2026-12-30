package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/certificates"

	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicationModes(t *testing.T) {
	for _, mode := range []string{"", "private", "internal", "public", "none", "unknown"} {
		b := "application: hello\n"
		if mode != "" {
			b += "visibility: " + mode + "\n"
		}
		out, err := route("lab.example.org", "acme", "shop", []byte(b))
		if mode == "unknown" {
			if err == nil {
				t.Fatal("unknown mode accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if mode == "none" {
			if len(out) != 0 {
				t.Fatal("disabled route emitted")
			}
			continue
		}
		ing := out[0]
		if ing["spec"].(M)["rules"].([]M)[0]["host"] != "shop.acme.apps.lab.example.org" {
			t.Fatal("wrong domain")
		}
		mw := ing["metadata"].(M)["annotations"].(M)["traefik.ingress.kubernetes.io/router.middlewares"].(string)
		want := "tenant-acme-qlab-scrub@kubernetescrd"
		if mode == "" {
			mode = "private"
		}
		if mode != "public" {
			want = "tenant-acme-qlab-" + mode + "@kubernetescrd," + want
		}
		if mw != want {
			t.Error(mw)
		}
	}
}
func TestPublicationAccess(t *testing.T) {
	for _, tc := range []struct {
		mode, groups string
		status       int
	}{
		{"internal", "other", 204}, {"private", "other, acme", 204}, {"private", "acme2, administrators", 403}, {"private", "", 403},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Remote-Groups") != "" {
				t.Error("forwarded untrusted groups")
			}
			w.Header().Set("Remote-User", "tester")
			w.Header().Set("Remote-Groups", tc.groups)
		}))
		req := httptest.NewRequest("GET", "/"+tc.mode, nil)
		req.Header.Set("X-Forwarded-Host", "shop.acme.apps.lab.test")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Remote-Groups", "acme")
		w := httptest.NewRecorder()
		authorize("lab.test", s.URL, s.Client()).ServeHTTP(w, req)
		s.Close()
		if w.Code != tc.status {
			t.Error(tc, w.Code)
		}
	}
}
func TestTenantCert(t *testing.T) {
	dir := t.TempDir()
	ca, err := certificates.LoadOrCreate(dir+"/ca", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := certificates.LoadOrCreate(dir+"/leaf", "*.acme.apps.lab.test", &ca)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca.Cert)
	block, _ := pem.Decode(pair.Cert)
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"shop.acme.apps.lab.test", "shop.other.apps.lab.test"} {
		_, err = leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: host})
		if (err == nil) != strings.Contains(host, ".acme.") {
			t.Error(host, err)
		}
	}
}
