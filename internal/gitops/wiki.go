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
				"Network":     {"3dbb9962e8faf7a714fcf36bf22620fbdf3e0937a99b28f5b9a163f4c082eb81"},
				"Home":        {"a543c5db2d160ec9cf036f355a850a07fa4617c288e478d92857edc095378cf5", "3f1a5dcaf3bf62ec01a6b91cf113d9f7d4eab9f004e7b0b09dd256345fb96424"},
				"Publication": {"b02b55c4b210b0fc255330e0559ab90814be7cd853cf84332f7ac1f21b63338b", "4d74df4f492783f459e4366d3bdd147dad8682189bd7ba69f8454ecdc5745d83"},
				"Deployment":  {"896e68abbaeed4f86ebdc8eafd3264865e867732aa81d89ae8038e74350bd30d"},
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
