package gitops

import (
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
		if err = a.ensure(root+"/page/"+name, root+"/new", M{"title": name, "message": "QLab · " + name, "content_base64": base64.StdEncoding.EncodeToString(raw)}); err != nil {
			return fmt.Errorf("wiki %s: %w", name, err)
		}
	}
	return nil
}
