package components

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"

	"github.com/qlab-platform/qlab-core/internal/platform"
	"gopkg.in/yaml.v3"
)

type Config struct {
	K3s        bool
	PostgreSQL bool
}

func Load(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	return decode(f)
}

func decode(r io.Reader) (Config, error) {
	var c Config
	d := yaml.NewDecoder(r)
	d.KnownFields(true)
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	if d.Decode(new(any)) != io.EOF {
		return c, errors.New("expected a single YAML document")
	}
	if c.PostgreSQL && !c.K3s {
		return c, errors.New("postgresql requires k3s")
	}
	return c, nil
}

type Component struct {
	Name  string
	apply func() error
}

func (cfg Config) Plan() ([]Component, error) {
	if !cfg.K3s {
		return nil, nil
	}
	if err := preflight(); err != nil {
		return nil, err
	}
	if err := validateK3s(); err != nil {
		return nil, err
	}
	var pending []Component
	ready := exec.Command("systemctl", "is-enabled", "--quiet", "k3s.service").Run() == nil && exec.Command("systemctl", "is-active", "--quiet", "k3s.service").Run() == nil && nodeReady()
	if ready {
		needed, err := platform.Cilium(false)
		if err != nil {
			return nil, err
		}
		ready = !needed
	}
	if !ready {
		pending = append(pending, Component{"k3s", func() error {
			if err := installK3s(); err != nil {
				return err
			}
			if err := run("systemctl", "enable", "--now", "k3s.service"); err != nil {
				return err
			}
			if _, err := platform.Cilium(true); err != nil {
				return fmt.Errorf("install Cilium: %w", err)
			}
			return waitReady()
		}})
	}
	if cfg.PostgreSQL {
		needed := true
		if ready {
			var err error
			needed, err = platform.Reconcile(false)
			if err != nil {
				return nil, err
			}
		}
		if needed {
			pending = append(pending, Component{"namespaces, cloudnativepg, secret, postgres", func() error { _, err := platform.Reconcile(true); return err }})
		}
	}
	return pending, nil
}

func preflight() error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return err
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs("/var", &fs); err != nil {
		return err
	}
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return err
	}
	var kb int
	if _, err = fmt.Sscanf(string(mem), "MemTotal: %d kB", &kb); err != nil {
		return err
	}
	if runtime.NumCPU() < 2 || kb < 2048*1024 || uint64(fs.Bavail)*uint64(fs.Bsize) < 2<<30 {
		return errors.New("requires 2 CPUs, 2048 MiB RAM and 2 GiB free on /var")
	}
	return nil
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)

	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func Apply(pending []Component) error {
	for _, c := range pending {
		if err := c.apply(); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
	}
	return nil
}
