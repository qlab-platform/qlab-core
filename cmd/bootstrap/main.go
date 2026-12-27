package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"

	"github.com/qlab-platform/qlab-core/internal/access"
	"github.com/qlab-platform/qlab-core/internal/base"
	"github.com/qlab-platform/qlab-core/internal/components"
	"github.com/qlab-platform/qlab-core/internal/gateway"
	"github.com/qlab-platform/qlab-core/internal/gitops"
	"github.com/qlab-platform/qlab-core/internal/host"
	"github.com/qlab-platform/qlab-core/internal/notifications"
	"github.com/qlab-platform/qlab-core/internal/observability"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "version":
			fmt.Println(buildVersion())
			return nil
		case "notify-security":
			return notifications.NotifySecurity()
		case "control-gateway":
			return gitops.ControlEdge()
		case "serve-gateway":
			return gateway.ServeGateway()
		case "grafana-sync":
			return gitops.GrafanaSync()
		case "worker-ready":
			return gitops.WorkerReady()
		case "serve-envs":
			return gitops.ServeEnvs()
		case "sync-secrets":
			return gitops.SyncSecrets()
		}
	}
	if len(os.Args) == 3 && os.Args[1] == "tenant-metrics" {
		return observability.ServeMetrics(os.Args[2])
	}
	if len(os.Args) == 2 && os.Args[1] == "watch-access" {
		return gitops.Watch()
	}
	if len(os.Args) == 3 && os.Args[1] == "publication-auth" {
		return gitops.Serve(os.Args[2])
	}
	if len(os.Args) == 2 && os.Args[1] == "generate-gitops" {
		return gitops.Generate()
	}
	if len(os.Args) == 2 && os.Args[1] == "hash-password" {
		return access.HashPassword()
	}
	if len(os.Args) < 2 {
		return errors.New(usage)
	}
	action := os.Args[1]
	updating := action == "_update" && len(os.Args) == 2
	install := action == "install" || updating
	accessMode := action == "access"
	var domain, path string
	if (action == "status" && len(os.Args) == 2) || updating || (action == "update" && len(os.Args) == 3) {
	} else if install || accessMode {
		if len(os.Args) < 3 || len(os.Args) > 4 {
			return errors.New(usage)
		}
		domain = os.Args[2]
		if err := access.ValidateDomain(domain); err != nil {
			return err
		}
		if len(os.Args) == 4 {
			path = os.Args[3]
		}
	} else if action == "security" && len(os.Args) == 3 && (os.Args[2] == "status" || os.Args[2] == "apply") {
	} else if action == "gateway" || action == "install-gateway" {
	} else if (action == "actions-test" && len(os.Args) == 4) || (action == "prepare-cilium" && len(os.Args) == 2) || (action == "gitops" && len(os.Args) == 2) || (action == "tenant" && len(os.Args) == 3) {
	} else if !valid(action) || (len(os.Args) != 2 && (len(os.Args) != 4 || os.Args[2] != "--config")) {
		return errors.New(usage)
	}
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return errors.New("run as root on Ubuntu 24.04")
	}
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return err
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, _ := strings.Cut(line, "=")
		fields[k] = strings.Trim(v, "\"'")
	}
	if fields["ID"] != "ubuntu" || fields["VERSION_ID"] != "24.04" {
		return errors.New("expected Ubuntu 24.04")
	}
	if action == "status" {
		fmt.Println(buildVersion())
		return host.Run("overview")
	}
	if action == "update" {
		return update(os.Args[2])
	}
	root, err := os.OpenRoot("/")
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := os.Open("/etc")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("bootstrap lock: %w", err)
	}
	if updating {
		domain, err = currentDomain()
		if err != nil {
			return err
		}
	}
	if action == "gateway" {
		return gitops.Gateway(os.Args[2:])
	}
	if action == "install-gateway" {
		return gitops.Gateway(os.Args[1:])
	}
	if action == "security" {
		if os.Args[2] == "status" {
			return errors.Join(host.Run("status"), gitops.GatewayHealth())
		}
		if _, err := os.Stat("/etc/systemd/system/k3s.service"); err != nil {
			return err
		}
		if err = host.Run("apply"); err != nil {
			return err
		}
		if err = gitops.Install(""); err != nil {
			return err
		}
		return host.Run("monitor")
	}
	changes, err := base.Plan(root)
	if err != nil {
		return err
	}
	if action == "actions-test" {
		return gitops.ActionsTest(os.Args[2], os.Args[3])
	}
	if action == "prepare-cilium" {
		return components.PrepareCilium()
	}
	if action == "gitops" {
		return gitops.Install("")
	}
	if action == "tenant" {
		return gitops.Install(os.Args[2])
	}
	if accessMode {
		if len(changes) != 0 {
			return errors.New("apply base first")
		}
		return access.Apply(domain, path)
	}
	for _, c := range changes {
		fmt.Printf("%s /%s %04o\n", c.Action, c.Path, c.Mode)
	}
	var selected components.Config
	if install {
		selected = components.Config{K3s: true, PostgreSQL: true}
	} else if len(os.Args) == 4 {
		selected, err = components.Load(os.Args[3])
		if err != nil {
			return err
		}
	}
	pending, err := selected.Plan()
	if err != nil {
		return err
	}
	for _, c := range pending {
		fmt.Println("ensure", c.Name)
	}
	if updating && len(pending) > 0 {
		return errors.New("core components not ready or changed; repair before updating")
	}
	if install {
		if err = base.Apply(root, changes); err != nil {
			return err
		}
		changes = nil
		if err = prepareRelease(updating); err != nil {
			return err
		}
	}
	count := len(changes) + len(pending)
	if (action == "apply" || install) && count > 0 {
		if err = base.Apply(root, changes); err != nil {
			return err
		}
		if err = components.Apply(pending); err != nil {
			return err
		}
		remaining, err := base.Plan(root)
		if err != nil {
			return err
		}
		left, err := selected.Plan()
		if err != nil {
			return err
		}
		if len(remaining)+len(left) > 0 {
			return errors.New("verification failed")
		}
	}
	if install {
		if err = access.Apply(domain, path); err != nil {
			return err
		}
		if err = gitops.Install(""); err != nil {
			return err
		}
		return finishRelease()
	}
	fmt.Printf("changes=%d\n", count)
	if action == "check" && count > 0 {
		return errors.New("installation requires changes")
	}
	return nil
}

func valid(s string) bool { return s == "plan" || s == "apply" || s == "check" }

const usage = "usage: qlab version | status | update FILE | bootstrap security status|apply or bootstrap install|access DOMAIN [users.yaml] or bootstrap plan|apply|check [--config qlab.yaml] or bootstrap hash-password | gitops | actions-test TENANT RUNNER | prepare-cilium | tenant NAME"
