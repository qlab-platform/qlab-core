package host

import (
	"gopkg.in/yaml.v3"
	"os/exec"
	"strings"
	"testing"
)

func TestHostFiles(t *testing.T) {
	entries, _ := files.ReadDir(".")
	for _, file := range entries {
		name := file.Name()
		b, err := files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, ".sh") {
			if out, e := exec.Command("bash", "-n", name).CombinedOutput(); e != nil {
				t.Fatalf("%s: %s", name, out)
			}
		}
		if strings.HasSuffix(name, ".yaml") {
			var cfg map[string]any
			if err = yaml.Unmarshal(b, &cfg); err != nil {
				t.Fatal(err)
			}
			if name == "k3s.yaml" && cfg["secrets-encryption"] != true {
				t.Fatal("missing encryption")
			}
			if name == "audit.yaml" {
				for _, r := range cfg["rules"].([]any) {
					switch r.(map[string]any)["level"] {
					case "Metadata", "None":
					default:
						t.Fatal("audit bodies forbidden")
					}
				}
			}
		}
	}
}
