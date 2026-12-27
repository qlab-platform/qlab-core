package gitops

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/environments"
)

// Build a deterministic single-layer image from the two static Linux binaries
// installed by bootstrap. No keys, host mounts, registry or build daemon.
func editorLayer(out io.Writer, files []string) error {
	layer := tar.NewWriter(out)
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err == nil {
			err = layer.WriteHeader(&tar.Header{Name: strings.TrimPrefix(path, "/"), Mode: 0555, Size: info.Size()})
		}
		if err == nil {
			_, err = io.Copy(layer, f)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return layer.Close()
}

func importEditorImage() (string, error) {
	layer, err := os.CreateTemp("", "qlab-envs-layer-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(layer.Name())
	defer layer.Close()
	hash := sha256.New()
	if err = editorLayer(io.MultiWriter(layer, hash), []string{"/opt/qlab/gitops", environments.SopsBin}); err != nil {
		return "", err
	}
	size, err := layer.Seek(0, io.SeekCurrent)
	if err != nil {
		return "", err
	}
	if _, err = layer.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	cfg, err := json.Marshal(M{"architecture": runtime.GOARCH, "os": "linux", "rootfs": M{"type": "layers", "diff_ids": []string{fmt.Sprintf("sha256:%x", hash.Sum(nil))}}, "config": M{"Entrypoint": []string{"/opt/qlab/gitops", "serve-envs"}, "User": "65532:65532"}})
	if err != nil {
		return "", err
	}
	tag := fmt.Sprintf("qlab.local/self/envs:%x", sha256.Sum256(cfg))
	manifest, err := json.Marshal([]M{{"Config": "config.json", "RepoTags": []string{tag}, "Layers": []string{"layer.tar"}}})
	if err != nil {
		return "", err
	}
	// containerd accepts Docker save archives. Stream the outer tar into K3s.
	cmd := exec.Command("/usr/local/bin/k3s", "ctr", "images", "import", "-")
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	archive := tar.NewWriter(stdin)
	for name, b := range map[string][]byte{"config.json": cfg, "manifest.json": manifest} {
		if err = archive.WriteHeader(&tar.Header{Name: name, Mode: 0444, Size: int64(len(b))}); err != nil {
			break
		}
		if _, err = archive.Write(b); err != nil {
			break
		}
	}
	if err == nil {
		err = archive.WriteHeader(&tar.Header{Name: "layer.tar", Mode: 0444, Size: size})
	}
	if err == nil {
		_, err = io.Copy(archive, layer)
	}
	if closeErr := archive.Close(); err == nil {
		err = closeErr
	}
	stdin.Close()
	if e := cmd.Wait(); e != nil {
		return "", fmt.Errorf("import editor image: %w", e)
	}
	return tag, err
}
