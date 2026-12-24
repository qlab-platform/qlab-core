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
	mp("launch", "24.04", "--name", vm, "--memory", "1G", "--disk", "6G")
	defer mp("delete", "--purge", vm)
	mp("transfer", bin, vm+":bootstrap")
	guest := func(args ...string) string { return mp(append([]string{"exec", vm, "--"}, args...)...) }
	guest("chmod", "+x", "bootstrap")
	expect := func(action string, n int) {
		t.Helper()
		out := guest("sudo", "./bootstrap", action)
		t.Log(out)
		if !strings.HasSuffix(strings.TrimSpace(out), fmt.Sprintf("changes=%d", n)) {
			t.Fatal(out)
		}
	}
	expect("plan", 4)
	expect("apply", 4)
	expect("apply", 0)
	guest("sudo", "chmod", "0777", "/var/lib/qlab")
	expect("apply", 1)
	expect("check", 0)
}
