package environments

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestEditorIsolation(t *testing.T) {
	if EditorHost("https://git.qlab.test") != "envs.self.qlab.test" {
		t.Fatal("unexpected service zone")
	}
	dep := editorDeployment("test:1", M{"app": editorName}, nil)
	if dep["metadata"].(M)["namespace"] != "qlab-self" {
		t.Fatal("unexpected namespace")
	}
	pod := dep["spec"].(M)["template"].(M)["spec"].(M)
	if pod["automountServiceAccountToken"] != false || pod["securityContext"].(M)["runAsNonRoot"] != true {
		t.Fatal("privileged pod")
	}
	for _, v := range pod["volumes"].([]M) {
		if v["hostPath"] != nil {
			t.Fatal("unexpected host mount")
		}
	}
}

func TestEditorLayer(t *testing.T) {
	d := t.TempDir()
	exe := filepath.Join(d, "editor")
	if err := os.WriteFile(exe, []byte("app"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "key"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := editorLayer(&buf, []string{exe}); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(&buf)
	h, err := r.Next()
	if err != nil || h.Mode != 0555 || filepath.IsAbs(h.Name) {
		t.Fatal("invalid binary entry", err)
	}
	if _, err = r.Next(); err != io.EOF {
		t.Fatal("unexpected image files")
	}
}
