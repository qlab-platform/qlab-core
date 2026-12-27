package endpoints

import (
	"regexp"
	"strings"
)

const ScrapePath = "qlab.io/metrics-path"

var endpointPath = regexp.MustCompile(`^/[a-zA-Z0-9._/-]*$`)

func Valid(port int, path string) bool {
	return port > 0 && port <= 65535 && len(path) <= 256 && endpointPath.MatchString(path) && !strings.Contains(path, "//") && !strings.Contains(path, "..")
}
