package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/certificates"

	"os"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
)

func appTLS(tenant, domain string) error {
	ca, err := certificates.LoadOrCreate(dir+"/apps-ca.json", "", nil)
	if err != nil {
		return err
	}
	if err = os.WriteFile("/etc/qlab/apps-ca.crt", ca.Cert, 0644); err != nil {
		return err
	}
	pair, err := certificates.LoadOrCreate(dir+"/tls-"+tenant+".json", "*."+tenant+".apps."+domain, &ca)
	if err != nil {
		return err
	}
	return kubecli.Apply(M{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls", "metadata": M{"name": "qlab-apps-tls", "namespace": "tenant-" + tenant}, "data": map[string][]byte{"tls.crt": pair.Cert, "tls.key": pair.Key}})
}
