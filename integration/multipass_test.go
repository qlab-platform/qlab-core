//go:build multipass

package integration

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBootstrap(t *testing.T) {
	vm := fmt.Sprintf("qlab-test-%d", time.Now().UnixNano())
	keep := os.Getenv("QLAB_KEEP") == "1"
	if keep {
		vm = os.Getenv("QLAB_VM")
		if vm == "" {
			vm = "qlab-k3s"
		}
	}
	mp := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("multipass", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	bin := t.TempDir() + "/bootstrap"
	build := exec.Command("go", "build", "-o", bin, "../cmd/bootstrap")
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	memory, disk := "4G", "16G"
	if os.Getenv("QLAB_FULL") == "1" {
		memory, disk = "6G", "26G"
	}
	mp("launch", "24.04", "--name", vm, "--memory", memory, "--disk", disk, "--cpus", "2")
	if keep {
		defer t.Logf("VM retained: multipass shell %s", vm)
	} else {
		defer mp("delete", "--purge", vm)
	}
	mp("transfer", "../qlab.yaml", vm+":qlab.yaml")
	mp("transfer", bin, vm+":bootstrap")
	guest := func(args ...string) string { return mp(append([]string{"exec", vm, "--"}, args...)...) }
	guest("chmod", "+x", "bootstrap")
	expect := func(action string, n int) {
		t.Helper()
		out := guest("sudo", "./bootstrap", action, "--config", "qlab.yaml")
		t.Log(out)
		if !strings.HasSuffix(strings.TrimSpace(out), fmt.Sprintf("changes=%d", n)) {
			t.Fatal(out)
		}
	}
	if os.Getenv("QLAB_FULL") == "1" {
		if prior := os.Getenv("QLAB_UPGRADE_FROM"); prior != "" {
			mp("transfer", prior, vm+":previous")
			guest("chmod", "+x", "previous")
			mp("transfer", "check-render.sh", vm+":check-render.sh")
			guest("sudo", "sh", "check-render.sh")
			guest("sudo", "./previous", "install", "qlab.test")
			mp("transfer", "check-upgrade.sh", vm+":check-upgrade.sh")
			guest("sudo", "sh", "check-upgrade.sh")
			t.Log("upgrade preserved administrator credentials, tenant key and monitoring volumes")
		} else {
			guest("sudo", "./bootstrap", "install", "qlab.test")
		}
		mp("transfer", "check-admin.sh", vm+":check-admin.sh")
		guest("sudo", "sh", "check-admin.sh")
		avatar, err := os.ReadFile("../internal/access/administrator.png")
		if err != nil {
			t.Fatal(err)
		}
		received := guest("sudo", "sh", "-ec", `curl -fsS --cacert /etc/qlab/access-ca.crt --resolve git.qlab.test:443:$(cat /etc/qlab/gitops/traefik) https://git.qlab.test/avatars/0e4388c33d9dadac653b348e7e716439 | sha256sum`)
		if !strings.HasPrefix(received, fmt.Sprintf("%x ", sha256.Sum256(avatar))) {
			t.Fatal("unexpected administrator avatar")
		}
		t.Log("verified administrator sign-in, privileges, avatar and repeat installation")
		return
	}
	expect("plan", 6)
	expect("apply", 6)
	snapshot := func() string {
		return guest("sudo", "sh", "-ec", `
 k3s kubectl -n qlab-infra get pvc qlab-pg-1 -o jsonpath='{.metadata.uid}:{.spec.volumeName}:{.status.phase}'
 k3s kubectl -n qlab-infra get secret qlab-pg-app -o jsonpath='{.metadata.uid}:{.metadata.resourceVersion}'
 k3s kubectl -n qlab-system get secret -l owner=helm,name=cnpg -o name
 `)
	}
	initial := snapshot()
	if !strings.Contains(initial, "Bound") || !strings.Contains(initial, "cnpg.v1") {
		t.Fatalf("unexpected state %s", initial)
	}
	sql := func(query string) string {
		return strings.TrimSpace(guest("sudo", "sh", "-ec", `
 k3s kubectl -n qlab-infra get secret qlab-pg-app -o jsonpath='{.data.password}' | base64 -d |
 k3s kubectl -n qlab-infra exec -i qlab-pg-1 -c postgres -- sh -ec 'export PGPASSWORD="$(cat)"; exec psql -XwAt -v ON_ERROR_STOP=1 -h qlab-pg-rw -U qlab -d qlab -c "$1"' sh "$1"
 `, "sh", query))
	}
	token := fmt.Sprint(time.Now().UnixNano())
	sql("CREATE TABLE bootstrap_probe (id bigint PRIMARY KEY); INSERT INTO bootstrap_probe VALUES (" + token + ");")
	verify := func() {
		if snapshot() != initial {
			t.Fatal("PVC, Secret or Helm release changed")
		}
		if sql("SELECT id FROM bootstrap_probe;") != token {
			t.Fatal("missing probe row")
		}
	}
	expect("apply", 0)
	verify()
	guest("sudo", "chmod", "0777", "/var/lib/qlab")
	expect("apply", 1)
	guest("sudo", "systemctl", "stop", "k3s.service")
	expect("apply", 2)
	expect("check", 0)
	verify()
	boot := guest("cat", "/proc/sys/kernel/random/boot_id")
	// A cold boot avoids racing the previous sshd during multipass restart.
	mp("stop", vm)
	mp("start", vm)
	if guest("cat", "/proc/sys/kernel/random/boot_id") == boot {
		t.Fatal("VM did not reboot")
	}
	// Wait for recovery without running the installer.
	guest("sudo", "sh", "-ec", `
 for i in $(seq 1 100); do
 if [ "$(k3s kubectl get nodes -o jsonpath='{.items[0].status.nodeInfo.bootID}' 2>/dev/null)" = "$(cat /proc/sys/kernel/random/boot_id)" ] && k3s kubectl -n qlab-infra exec qlab-pg-1 -c postgres -- pg_isready -d qlab >/dev/null 2>&1; then break; fi
 if [ "$i" = 100 ]; then echo "database did not recover"; exit 1; fi
 sleep 3
 done
 k3s kubectl -n qlab-infra wait --for=condition=Ready pod/qlab-pg-1 --timeout=300s
 k3s kubectl -n qlab-system rollout status deployment/cnpg --timeout=300s
 k3s kubectl -n qlab-infra wait --for=condition=Ready cluster.postgresql.cnpg.io/qlab-pg --timeout=300s
 `)
	verify()
	expect("check", 0)
	expect("apply", 0)
	verify()
	t.Log("reboot verified: row, PVC, Secret and Helm revision preserved")
}
