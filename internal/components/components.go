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
	return c, nil
}

type Component struct {
	Name, Package, Unit string
	ready               func() bool
	setup               func() error
}

func installed(pkg string) bool {
	b, err := exec.Command("dpkg-query", "-W", "-f=${db:Status-Status}", pkg).Output()
	return err == nil && string(b) == "installed"
}

func (cfg Config) Plan() ([]Component, error) {
	if !cfg.K3s && !cfg.PostgreSQL {
		return nil, nil
	}
	if err := preflight(); err != nil {
		return nil, err
	}
	var list, pending []Component
	if cfg.K3s {
		if err := validateK3s(); err != nil {
			return nil, err
		}
		list = append(list, Component{"k3s", "", "k3s.service", nodeReady, waitReady})
	}
	if cfg.PostgreSQL {
		list = append(list, Component{"postgresql", "postgresql-16", "postgresql@16-main.service", databaseReady, setupDatabase})
	}
	for _, c := range list {
		if (c.Package != "" && !installed(c.Package)) || exec.Command("systemctl", "is-enabled", "--quiet", c.Unit).Run() != nil || exec.Command("systemctl", "is-active", "--quiet", c.Unit).Run() != nil || !c.ready() {
			pending = append(pending, c)
		}
	}
	return pending, nil
}

func preflight() error {
	for _, tool := range []string{"apt-get", "systemctl", "dpkg-query", "runuser"} {
		if _, err := exec.LookPath(tool); err != nil {
			return err
		}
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
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func Apply(pending []Component) error {
	var packages []string
	for _, c := range pending {
		if c.Package != "" && !installed(c.Package) {
			packages = append(packages, c.Package)
		}
	}
	if len(packages) > 0 {
		if err := run("apt-get", "-o", "Acquire::Retries=2", "update"); err != nil {
			return err
		}
		if err := run("apt-get", append([]string{"-o", "DPkg::Lock::Timeout=120", "install", "--no-remove", "-y"}, packages...)...); err != nil {
			return err
		}
	}
	for _, c := range pending {
		if c.Name == "k3s" {
			if err := installK3s(); err != nil {
				return err
			}
		}
		if err := run("systemctl", "enable", "--now", c.Unit); err != nil {
			return err
		}
		if c.setup != nil {
			if err := c.setup(); err != nil {
				return err
			}
		}
	}
	return nil
}
