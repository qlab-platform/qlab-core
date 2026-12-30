package gitops

import (
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/certificates"
)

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
