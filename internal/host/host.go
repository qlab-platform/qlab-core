package host

import (
	"embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

//go:embed *.sh node.py *.yaml *.nft
var files embed.FS

func Run(action string) error {
	dir, err := os.MkdirTemp("/run", "qlab-security-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	entries, err := files.ReadDir(".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		b, err := files.ReadFile(e.Name())
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(dir, e.Name()), b, 0600); err != nil {
			return err
		}
	}
	cmd := exec.Command("/bin/bash", "host.sh", action)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "DEBIAN_FRONTEND=noninteractive"}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("host security %s: %w", action, err)
	}
	return nil
}
