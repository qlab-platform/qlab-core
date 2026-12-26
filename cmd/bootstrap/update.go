package main

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/access"
	"github.com/qlab-platform/qlab-core/internal/host"
)

const installed = "/usr/local/bin/qlab"
const releaseDir = "/etc/qlab/release"

var version = "0.1.0"
var revision = "unknown"

func buildVersion() string {
	sha := revision
	if sha == "unknown" {
		if info, ok := debug.ReadBuildInfo(); ok {
			for _, s := range info.Settings {
				if s.Key == "vcs.revision" {
					sha = s.Value
				}
			}
		}
	}
	return "QLab " + version + " (" + sha + ")"
}

// Publish in the target directory so rename never crosses filesystems.
func publish(path string, r io.Reader, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".qlab-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = io.Copy(f, r); err != nil {
		return err
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func copyExecutable(source, target string) error {
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 512<<20 {
		return errors.New("expected a regular QLab binary")
	}
	return publish(target, f, 0755)
}

// Stage before acquiring the installation lock. The new binary takes that
// lock and runs its own reconciliation code, including newly added migrations.
func update(source string) error {
	if _, err := currentDomain(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(installed), ".qlab-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	candidate := filepath.Join(dir, "qlab")
	if err = copyExecutable(source, candidate); err != nil {
		return err
	}
	if err = validateCandidate(candidate, runtime.GOARCH); err != nil {
		return err
	}
	cmd := exec.Command(candidate, "_update")
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root"}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("update failed; check state before retrying: %w", err)
	}
	return nil
}

func currentDomain() (string, error) {
	var cfg struct{ Domain string }
	b, err := os.ReadFile("/etc/qlab/access.json")
	if err != nil {
		return "", err
	}
	if err = json.Unmarshal(b, &cfg); err != nil {
		return "", err
	}
	for _, path := range []string{"/etc/qlab/gitops/enabled", "/etc/qlab/gitops/tenants"} {
		data, e := os.ReadFile(path)
		if e != nil || len(bytes.TrimSpace(data)) == 0 {
			return "", fmt.Errorf("restore missing installation state %s before updating", path)
		}
	}
	return cfg.Domain, access.ValidateDomain(cfg.Domain)
}

type migration struct {
	id   int
	name string
	run  func() error
}

// Append only. A crash between run and checkpoint repeats this step.
func migrate(dir string, steps []migration) error {
	path := filepath.Join(dir, "schema.json")
	var done int
	b, err := os.ReadFile(path)
	if err == nil {
		if string(bytes.TrimSpace(b)) == "null" {
			return errors.New("invalid migration checkpoint")
		}
		if err = json.Unmarshal(b, &done); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if done < 0 || done > len(steps) {
		return fmt.Errorf("unsupported installed schema %d", done)
	}
	for i, s := range steps {
		if s.id != i+1 || s.run == nil {
			return errors.New("invalid migration order")
		}
	}
	for _, s := range steps[done:] {
		fmt.Printf("Migration %04d %s\n", s.id, s.name)
		if err = s.run(); err != nil {
			return fmt.Errorf("migration %d: %w", s.id, err)
		}
		if err = publish(path, strings.NewReader(fmt.Sprintln(s.id)), 0600); err != nil {
			return err
		}
	}
	return nil
}

func checksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Legacy installations may have been started from ~/bootstrap. Their
// root-owned copy under /opt/qlab is the same executable used by Argo.
func preservePrevious(updating bool) error {
	source := installed
	prev, err := checksum(source)
	if os.IsNotExist(err) && updating {
		source = "/opt/qlab/gitops"
		prev, err = checksum(source)
	}
	if os.IsNotExist(err) && !updating {
		return nil
	}
	if err != nil {
		return err
	}
	next, err := checksum("/proc/self/exe")
	if err != nil {
		return err
	}
	if next == prev {
		return nil
	}
	return copyExecutable(source, installed+".previous")
}

func prepareRelease(updating bool) error {
	if err := os.MkdirAll(releaseDir, 0700); err != nil {
		return err
	}
	if updating {
		old, _ := os.ReadFile(releaseDir + "/version")
		from := strings.TrimSpace(string(old))
		if from == "" {
			from = "legacy"
		}
		fmt.Printf("Updating %s -> %s\n", from, buildVersion())
	}
	if err := preservePrevious(updating); err != nil {
		return err
	}
	prepared := false
	steps := []migration{
		{1, "host security", func() error {
			prepared = true
			if updating {
				return host.Run("apply")
			}
			return host.Run("prepare")
		}},
	}
	if err := migrate(releaseDir, steps); err != nil {
		return err
	}
	if !prepared {
		return host.Run("prepare")
	}
	return nil
}

func finishRelease() error {
	if err := host.Run("monitor"); err != nil {
		return err
	}
	if err := copyExecutable("/proc/self/exe", installed); err != nil {
		return err
	}
	if err := publish(releaseDir+"/version", strings.NewReader(buildVersion()+"\n"), 0644); err != nil {
		return err
	}
	fmt.Println(buildVersion(), "ready")
	return nil
}

func validateCandidate(candidate, arch string) error {
	bin, err := elf.Open(candidate)
	if err != nil {
		return err
	}
	defer bin.Close()
	if bin.Machine != map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[arch] {
		return fmt.Errorf("wrong architecture for %s", arch)
	}
	info, err := buildinfo.ReadFile(candidate)
	if err != nil || info.Path != "github.com/qlab-platform/qlab-core/cmd/bootstrap" {
		return errors.New("expected a QLab bootstrap build")
	}
	return nil
}
