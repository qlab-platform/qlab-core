package kubecli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func Run(data []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("/usr/local/bin/k3s", append([]string{"kubectl"}, args...)...)
	cmd.Stdin = bytes.NewReader(data)
	b, err := cmd.Output()
	if err != nil {
		if !bytes.Contains(data, []byte("Secret")) && !strings.Contains(strings.Join(args, " "), "token") {
			if e, ok := err.(*exec.ExitError); ok {
				fmt.Fprint(os.Stderr, string(e.Stderr))
			}
		}
		return nil, fmt.Errorf("kubectl %s failed: %w", args[0], err)
	}
	return b, nil
}
