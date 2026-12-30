package main

import (
	"github.com/qlab-platform/qlab-core/internal/installer"

	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"

	"github.com/qlab-platform/qlab-core/internal/access"
	"github.com/qlab-platform/qlab-core/internal/base"
	"github.com/qlab-platform/qlab-core/internal/cli"
	"github.com/qlab-platform/qlab-core/internal/components"
	"github.com/qlab-platform/qlab-core/internal/gateway"
	"github.com/qlab-platform/qlab-core/internal/gitops"
	"github.com/qlab-platform/qlab-core/internal/host"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	args := os.Args[1:]
	if worker := workerCommand(args); worker != nil {
		return worker()
	}
	cmd, err := cli.Parse(args)
	if err != nil {
		return err
	}
	return runHost(cmd)
}
func runHost(cmd cli.Command) error {
	action := cmd.Action
	updating := action == "_update"
	install := action == "install" || updating
	domain, path := cmd.Domain, cmd.Users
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
		return update(cmd.Args[0])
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
		return gitops.Gateway(cmd.Args)
	}
	if action == "install-gateway" {
		return gitops.Gateway(append([]string{action}, cmd.Args...))
	}
	if action == "security" {
		if cmd.Args[0] == "status" {
			return errors.Join(host.Run("status"), gateway.Health())
		}
		if _, err := os.Stat("/etc/systemd/system/k3s.service"); err != nil {
			return err
		}
		if err = host.Run("apply"); err != nil {
			return err
		}
		if err = installer.Install(&gitops.Platform{}, ""); err != nil {
			return err
		}
		return host.Run("monitor")
	}
	changes, err := base.Plan(root)
	if err != nil {
		return err
	}
	if action == "actions-test" {
		return gitops.ActionsTest(cmd.Args[0], cmd.Args[1])
	}
	if action == "prepare-cilium" {
		return components.PrepareCilium()
	}
	if action == "gitops" {
		return installer.Install(&gitops.Platform{}, "")
	}
	if action == "tenant" {
		return installer.Install(&gitops.Platform{}, cmd.Args[0])
	}
	if action == "access" {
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
	} else if len(cmd.Args) == 2 {
		selected, err = components.Load(cmd.Config)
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
		if err = installer.Install(&gitops.Platform{}, ""); err != nil {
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
