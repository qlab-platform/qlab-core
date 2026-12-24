package gitops

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"fmt"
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
			original := map[string]string{"Home": "a543c5db2d160ec9cf036f355a850a07fa4617c288e478d92857edc095378cf5", "Publication": "b02b55c4b210b0fc255330e0559ab90814be7cd853cf84332f7ac1f21b63338b"}
			if fmt.Sprintf("%x", sha256.Sum256(current.Content)) == original[name] {
				err = a.call("PATCH", page, body, nil)
			}
		}
		if err != nil {
			return fmt.Errorf("wiki %s: %w", name, err)
		}
	}
	return nil
}
