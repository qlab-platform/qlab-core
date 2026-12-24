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
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) == 2 && os.Args[1] == "hash-password" {
		return access.HashPassword()
	}
	accessMode := len(os.Args) == 4 && os.Args[1] == "access"
	if !accessMode && ((len(os.Args) != 2 && (len(os.Args) != 4 || os.Args[2] != "--config")) || !valid(os.Args[1])) {
		return errors.New("usage: bootstrap plan|apply|check [--config qlab.yaml] or bootstrap access DOMAIN users.yaml")
	}
	action := os.Args[1]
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
	changes, err := base.Plan(root)
	if err != nil {
		return err
	}
	if accessMode {
		if len(changes) != 0 {
			return errors.New("apply base first")
		}
		return access.Apply(os.Args[2], os.Args[3])
	}
	for _, c := range changes {
		fmt.Printf("%s /%s %04o\n", c.Action, c.Path, c.Mode)
	}
	var selected components.Config
	if len(os.Args) == 4 {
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
	count := len(changes) + len(pending)
	if action == "apply" && count > 0 {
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
	fmt.Printf("changes=%d\n", count)
	if action == "check" && count > 0 {
		return errors.New("installation requires changes")
	}
	return nil
}

func valid(s string) bool { return s == "plan" || s == "apply" || s == "check" }
