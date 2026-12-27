package tenants

import (
	"fmt"
	"strings"
)

type M = map[string]any

func Roles(names []string) (M, error) {
	mapping := M{"administrators": M{"qlab": []string{"administrators"}}}
	root := M{}
	for _, name := range names {
		if strings.HasSuffix(name, "-admins") {
			return nil, fmt.Errorf("tenant %s overlaps reserved admin groups", name)
		}
		mapping[name] = M{name: []string{"members", "project-readers"}}
		mapping[name+"-admins"] = M{name: []string{"Owners"}}
		root[name] = []string{"members", "project-readers"}
	}
	mapping["forgejo-admins"] = root
	return mapping, nil
}
