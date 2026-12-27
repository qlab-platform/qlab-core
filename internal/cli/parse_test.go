package cli

import (
	"strings"
	"testing"
)

func TestHostCommands(t *testing.T) {
	for _, input := range []string{"status", "install qlab.test", "access qlab.test users.yaml", "plan --config local.yaml", "apply", "check", "tenant demo", "gitops", "_update", "update ./next", "security status", "gateway list", "install-gateway x", "actions-test acme runner", "prepare-cilium"} {
		if _, err := Parse(strings.Fields(input)); err != nil {
			t.Errorf("%s: %v", input, err)
		}
	}
	for _, input := range []string{"", "_update x", "update", "access", "security remove", "tenant", "install bad..domain", "apply --bad x", "check x", "actions-test demo", "gitops demo", "unknown"} {
		if _, err := Parse(strings.Fields(input)); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}
