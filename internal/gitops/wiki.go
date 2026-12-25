package gitops

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
)

//go:embed wiki/*.md
var pages embed.FS

func (a api) wiki() error {
	root := "/repos/qlab/resources/wiki"
	files, err := pages.ReadDir("wiki")
	if err != nil {
		return err
	}
	for _, f := range files {
		name := strings.TrimSuffix(f.Name(), ".md")
		raw, err := pages.ReadFile("wiki/" + f.Name())
		if err != nil {
			return err
		}
		page := root + "/page/" + name
		body := M{"title": name, "message": "QLab · " + name, "content_base64": base64.StdEncoding.EncodeToString(raw)}
		var current struct {
			Content []byte `json:"content_base64"`
		}
		err = a.call("GET", page, nil, &current)
		if err == notFound {
			err = a.call("POST", root+"/new", body, nil)
		} else if err == nil {
			// Migrate only unedited pages from the previous release.
			original := map[string][]string{
				"Registry":    {"f7fa319977e674b6d9b2ac097fd3a4256f3c080517ba0852846732cc654957bb"},
				"Users":       {"8cd1829b31c940b8da431adf30d013c4c08f681c6bd50853c1d518645fac9859"},
				"Resources":   {"f278b8ae83b6738cad0168e2a6bf50e9b0cd4e8a765adafa09dd0bb9c8caf1b2", "5186cd9a4f162ecccb19318ea842c614bc11f4336ad965e991ba3ecbb268a210"},
				"Network":     {"8948e2760b1addb5b1da3794c9a3134dd212ff17faf8e67d6f3558653ed77141", "3dbb9962e8faf7a714fcf36bf22620fbdf3e0937a99b28f5b9a163f4c082eb81"},
				"Home":        {"75c3bdb7fe7eeabe29f30daa343aa63690a60ded88b3b82070685f208feabe8c", "8875053f93a385a47ce9e42dadf744bc0148120ac80b049af50f87981c72ad2f", "77a2697d4b6dc2ec0138dc39c6f083ccaaa4de1dbb5e8dc5e354aaf78d8b1aeb", "a543c5db2d160ec9cf036f355a850a07fa4617c288e478d92857edc095378cf5", "3f1a5dcaf3bf62ec01a6b91cf113d9f7d4eab9f004e7b0b09dd256345fb96424"},
				"Publication": {"b305a211d7c7d40c45f8b85ef8a8cc06bd0ce8127037afd7a3be7ce1709637cb", "b02b55c4b210b0fc255330e0559ab90814be7cd853cf84332f7ac1f21b63338b", "4d74df4f492783f459e4366d3bdd147dad8682189bd7ba69f8454ecdc5745d83"},
				"Deployment":  {"4d825b88768201019e467c0a4f85873370e50a6d6c4ca26138db1af6d618bb32", "fc1d8daab6379459917375d2723e11a5a584dd1158297b53359ea40ed949fc04", "896e68abbaeed4f86ebdc8eafd3264865e867732aa81d89ae8038e74350bd30d"},
			}
			if slices.Contains(original[name], fmt.Sprintf("%x", sha256.Sum256(current.Content))) {
				err = a.call("PATCH", page, body, nil)
			}
		}
		if err != nil {
			return fmt.Errorf("wiki %s: %w", name, err)
		}
	}
	return nil
}
