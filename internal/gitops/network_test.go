package gitops

import (
	"strings"
	"testing"
)

const examplePolicy = `application: accounting
ingress:
  - from:
      applications: [backend]
      ports: [TCP/8080, UDP/9000]
egress:
  - to:
      dnsNames: [example.org]
      ports: [TCP/443]
`

func TestNetwork(t *testing.T) {
	for _, tenant := range []string{"acme", "studio"} {
		result, err := resources("qlab.test", tenant, "network", "accounting", []byte(examplePolicy))
		if err != nil || len(result) != 2 {
			t.Fatal(err)
		}
		for _, obj := range result {
			if obj["metadata"].(M)["namespace"] != "tenant-"+tenant {
				t.Fatal(obj)
			}
		}
		external := result[1]
		if external["kind"] != "CiliumNetworkPolicy" || external["apiVersion"] != "cilium.io/v2" {
			t.Fatal(external)
		}
		ext := external["spec"].(M)
		if ext["endpointSelector"].(M)["matchLabels"].(M)["app"] != "app-accounting" {
			t.Fatal(ext)
		}
		fqdn := ext["egress"].([]M)[0]
		if fqdn["toFQDNs"].([]M)[0]["matchName"] != "example.org" {
			t.Fatal(fqdn)
		}
		port := fqdn["toPorts"].([]M)[0]
		if port["serverNames"].([]string)[0] != "example.org" || port["ports"].([]M)[0]["port"] != "443" {
			t.Fatal(port)
		}
		spec := result[0]["spec"].(M)
		incoming := spec["ingress"].([]M)[0]
		peer := incoming["from"].([]M)[0]
		if len(peer) != 1 || peer["podSelector"].(M)["matchLabels"].(M)["app"] != "app-backend" {
			t.Fatal(peer)
		}
		if incoming["ports"].([]M)[1]["protocol"] != "UDP" {
			t.Fatal(incoming)
		}
	}
	for _, pair := range [][2]string{{"accounting", "other"}, {"backend", "other/backend"}, {"backend", "app.backend"}, {"backend", "*"}, {"[backend]", "[]"}, {"TCP/8080", "TCP/0"}, {"TCP/8080", "TCP/65536"}, {"TCP/8080", "ICMP/1"}, {"example.org", "*.org"}, {"example.org", "api.qlab.test"}, {"example.org", "127.0.0.1"}, {"TCP/443", "UDP/443"}, {"dnsNames", "dnsName"}} {
		if _, err := network("qlab.test", "acme", "accounting", []byte(strings.ReplaceAll(examplePolicy, pair[0], pair[1]))); err == nil {
			t.Error(pair)
		}
	}
}
func TestExposure(t *testing.T) {
	var a, b networkFile
	if decode([]byte(examplePolicy), &a) != nil || decode([]byte(examplePolicy), &b) != nil {
		t.Fatal()
	}
	b.Application = "backend"
	b.Ingress[0].From.Applications = []string{"proxy"}
	b.Ingress[0].From.AllowPublic = true
	if checkExposure([]string{"proxy"}, []networkFile{a, b}) == nil {
		t.Fatal("indirect public path")
	}
	if checkExposure([]string{"backend"}, []networkFile{a}) == nil {
		t.Fatal("direct public path")
	}
	if err := checkExposure(nil, []networkFile{a, b}); err != nil {
		t.Fatal(err)
	}
	a.Ingress[0].From.AllowPublic = true
	if err := checkExposure([]string{"proxy"}, []networkFile{a, b}); err != nil {
		t.Fatal(err)
	}
}
func TestOwnerTransfer(t *testing.T) {
	old := []byte("owners: {users: [alice]}\n")
	next := []byte("owners: {users: [bob]}\nimage: docker.io/test/app:1\nport: 80\nreplicas: 1")
	if (api{}).allowed("acme", "deployments", "shop", "bob", old, next) == nil {
		t.Fatal("self assignment")
	}
	if (deploymentFile{}).owns("bob") || !(deploymentFile{}).owns("administrator") {
		t.Fatal("legacy fallback")
	}
}
