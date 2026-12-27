package registry

import (
	"errors"
	"strings"
)

const PullSecret = "qlab-registry"

func LocalImage(domain, tenant, image string) (bool, error) {
	host, path, _ := strings.Cut(image, "/")
	local := "git." + domain
	if !strings.EqualFold(strings.TrimRight(host, "."), local) {
		return false, nil
	}
	name, _, _ := strings.Cut(path, ":")
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false, errors.New("invalid registry path")
		}
	}
	if host != local || !strings.HasPrefix(path, tenant+"/") {
		return false, errors.New("registry image must belong to " + local + "/" + tenant)
	}
	return true, nil
}
