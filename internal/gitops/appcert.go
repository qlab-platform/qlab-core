package gitops

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/state"
)

type keyPair struct{ Cert, Key []byte }

func getPair(path, dns string, ca *keyPair) (keyPair, error) {
	var pair keyPair
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &pair); err != nil {
			return pair, err
		}
		block, _ := pem.Decode(pair.Cert)
		if block == nil {
			return pair, errors.New("invalid local certificate")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return pair, err
		}
		if time.Until(cert.NotAfter) > 30*24*time.Hour && (ca == nil || cert.Subject.CommonName == "QLab application" && len(cert.DNSNames) == 1 && cert.DNSNames[0] == dns) {
			return pair, nil
		}
		if ca == nil {
			return pair, errors.New("renew local application CA before continuing")
		}
	} else if !os.IsNotExist(err) {
		return pair, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return pair, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return pair, err
	}
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "QLab publications"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), BasicConstraintsValid: true}
	parent, signer := cert, k
	if ca == nil {
		cert.IsCA = true
		cert.KeyUsage = x509.KeyUsageCertSign
		cert.NotAfter = now.AddDate(3, 0, 0)
	} else {
		cert.Subject.CommonName = "QLab application"
		cert.DNSNames = []string{dns}
		cert.KeyUsage = x509.KeyUsageDigitalSignature
		cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		p, _ := pem.Decode(ca.Cert)
		if p == nil {
			return pair, errors.New("invalid CA")
		}
		parent, err = x509.ParseCertificate(p.Bytes)
		if err != nil {
			return pair, err
		}
		key, _ := pem.Decode(ca.Key)
		if key == nil {
			return pair, errors.New("invalid CA key")
		}
		signer, err = x509.ParseECPrivateKey(key.Bytes)
		if err != nil {
			return pair, err
		}
		if cert.NotAfter.After(parent.NotAfter) {
			cert.NotAfter = parent.NotAfter
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, parent, &k.PublicKey, signer)
	if err != nil {
		return pair, err
	}
	private, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return pair, err
	}
	pair = keyPair{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: private})}
	data, err = json.Marshal(pair)
	if err != nil {
		return pair, err
	}
	return pair, state.Save(path, data)
}

func appTLS(tenant, domain string) error {
	ca, err := getPair(dir+"/apps-ca.json", "", nil)
	if err != nil {
		return err
	}
	if err = os.WriteFile("/etc/qlab/apps-ca.crt", ca.Cert, 0644); err != nil {
		return err
	}
	pair, err := getPair(dir+"/tls-"+tenant+".json", "*."+tenant+".apps."+domain, &ca)
	if err != nil {
		return err
	}
	return kubecli.Apply(M{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls", "metadata": M{"name": "qlab-apps-tls", "namespace": "tenant-" + tenant}, "data": map[string][]byte{"tls.crt": pair.Cert, "tls.key": pair.Key}})
}
