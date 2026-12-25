package gitops

import (
	"strings"
	"testing"
)

func TestWikiInstallationDomain(t *testing.T) {
	a := api{url: "https://git.lab.example.org"}
	for page, host := range map[string]string{"Environments": "envs.self.lab.example.org", "Publication": "shop.acme.apps.lab.example.org", "Registry": "git.lab.example.org"} {
		b, err := pages.ReadFile("wiki/" + page + ".md")
		if err != nil {
			t.Fatal(err)
		}
		text := string(a.wikiContent(b))
		if strings.Contains(text, "qlab.test") || strings.Contains(text, "{{DOMAIN}}") || !strings.Contains(text, host) {
			t.Error(page)
		}
	}
}
