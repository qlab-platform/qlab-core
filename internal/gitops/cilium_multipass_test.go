//go:build multipass

package gitops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/qlab-platform/qlab-core/internal/networking"
)

// Both sites must first work from an unrestricted pod. Reverse the permission
// and revoke it so a failed DNS resolver or broken uplink cannot pass the test.
func TestCiliumEgress(t *testing.T) {
	vm := os.Getenv("QLAB_VM")
	if vm == "" {
		t.Skip("set QLAB_VM")
	}
	tenant := fmt.Sprintf("probe-%d", time.Now().UnixNano())
	ns := "tenant-" + tenant
	run := func(input []byte, args ...string) string {
		t.Helper()
		cmd := exec.Command("multipass", append([]string{"exec", vm, "--", "sudo", "k3s", "kubectl", "-n", ns}, args...)...)
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	apply := func(item M) {
		b, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		run(b, "apply", "-f", "-")
	}
	run(nil, "create", "namespace", ns)
	defer run(nil, "delete", "namespace", ns, "--wait=false")
	apply(networking.DNSPolicy(ns, M{"matchLabels": M{"app": "app-probe"}}))
	for _, name := range []string{"control", "probe"} {
		run(nil, "run", name, "--image=docker.io/nginxinc/nginx-unprivileged:1.27-alpine", "--labels=app=app-"+name, "--restart=Never", "--command", "--", "sleep", "600")
	}
	run(nil, "wait", "--for=condition=Ready", "pod", "--all", "--timeout=2m")
	check := func(pod, want string) {
		t.Helper()
		out := run(nil, "exec", pod, "--", "sh", "-ec", `
 for domain in example.com www.iana.org;do
   nslookup "$domain." >/dev/null
   if curl -4 -fsS -o /dev/null --noproxy '*' --max-time 6 "https://$domain/" 2>/dev/null;then printf Y;else printf N;fi
 done`)
		t.Logf("%s: example.com, www.iana.org = %s", pod, out)
		if strings.TrimSpace(out) != want {
			t.Fatalf("expected %s", want)
		}
	}
	check("control", "YY")
	for _, test := range []struct{ host, want string }{{"example.com", "YN"}, {"www.iana.org", "NY"}} {
		rules, err := networking.Render("qlab.test", tenant, "probe", []byte(fmt.Sprintf("application: probe\negress:\n  - to:\n      dnsNames: [%s]\n      ports: [TCP/443]\n", test.host)))
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range rules {
			apply(item)
		}
		time.Sleep(4 * time.Second)
		check("probe", test.want)
	}
	run(nil, "delete", "ciliumnetworkpolicy", "external-probe")
	time.Sleep(4 * time.Second)
	check("probe", "NN")
	check("control", "YY")
}
