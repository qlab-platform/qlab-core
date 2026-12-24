//go:build multipass

package integration

import (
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
	mp("launch", "24.04", "--name", vm, "--memory", "4G", "--disk", "16G", "--cpus", "2")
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
	expect("plan", 5)
	expect("apply", 5)
	expect("apply", 0)
	guest("sudo", "chmod", "0777", "/var/lib/qlab")
	expect("apply", 1)
	guest("sudo", "k3s", "kubectl", "get", "nodes")
	guest("sudo", "systemctl", "stop", "k3s.service")
	expect("apply", 1)
	expect("check", 0)
}
