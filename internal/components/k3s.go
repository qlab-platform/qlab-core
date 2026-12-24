package components

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const binary = "/usr/local/bin/k3s"
const service = "/etc/systemd/system/k3s.service"
const unit = `[Unit]
Description=QLab K3s server
After=network-online.target
Wants=network-online.target

[Service]
Type=notify
ExecStart=/usr/local/bin/k3s server
KillMode=process
Delegate=yes
Restart=always
RestartSec=5
LimitNOFILE=1048576
TasksMax=infinity
TimeoutStartSec=240

[Install]
WantedBy=multi-user.target
`

var releases = map[string]struct{ file, sum string }{
	"arm64": {"k3s-arm64", "01b36617b995c4f796072a711c52eb82631cb7340e0de07884b80ff6125118f0"},
	"amd64": {"k3s", "ad6b0a993104a25431e33689048daa021c446e0dbe084da22ab3efe4cea65107"},
}

func validateK3s() error {
	if _, ok := releases[runtime.GOARCH]; !ok {
		return fmt.Errorf("unsupported architecture %s", runtime.GOARCH)
	}
	for _, path := range []string{binary, service} {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unexpected file type: %s", path)
		}
		if path == service {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if string(data) != unit {
				return fmt.Errorf("refusing to replace existing %s", path)
			}
		} else {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			if err := verify(f, io.Discard); err != nil {
				return err
			}
		}
	}
	return nil
}

func verify(src io.Reader, dst io.Writer) error {
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(src, 256<<20)); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != releases[runtime.GOARCH].sum {
		return fmt.Errorf("K3s binary checksum mismatch")
	}
	return nil
}

func publish(path string, mode os.FileMode, write func(io.Writer) error) error {
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".qlab-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = write(f); err != nil {
		return err
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

func installK3s() error {
	err := publish(binary, 0755, func(w io.Writer) error {
		client := http.Client{Timeout: 10 * time.Minute}
		resp, err := client.Get("https://github.com/k3s-io/k3s/releases/download/v1.37.4%2Bk3s1/" + releases[runtime.GOARCH].file)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("K3s download: %s", resp.Status)
		}
		return verify(resp.Body, w)
	})
	if err != nil {
		return err
	}
	if err = publish(service, 0644, func(w io.Writer) error { _, err := io.WriteString(w, unit); return err }); err != nil {
		return err
	}
	return run("systemctl", "daemon-reload")
}

func nodeReady() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "kubectl", "get", "nodes", "-o", `jsonpath={.items[*].status.conditions[?(@.type=="Ready")].status}`).Output()
	return err == nil && strings.TrimSpace(string(out)) == "True"
}

func waitReady() error {
	for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
		if nodeReady() {
			return nil
		}
	}
	return fmt.Errorf("K3s node did not become Ready; inspect journalctl -u k3s")
}
