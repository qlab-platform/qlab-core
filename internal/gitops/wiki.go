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

func (a repositoryAdmin) wikiContent(raw []byte) []byte {
	return []byte(strings.ReplaceAll(string(raw), "{{DOMAIN}}", strings.TrimPrefix(a.URL, "https://git.")))
}

func (a repositoryAdmin) wiki() error {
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
		raw = a.wikiContent(raw)
		page := root + "/page/" + name
		body := M{"title": name, "message": "QLab · " + name, "content_base64": base64.StdEncoding.EncodeToString(raw)}
		var current struct {
			Content []byte `json:"content_base64"`
		}
		err = a.Call("GET", page, nil, &current)
		if err == notFound {
			err = a.Call("POST", root+"/new", body, nil)
		} else if err == nil {
			// Migrate only unedited pages from the previous release.
			original := map[string][]string{
				"Environments": {"249349183b4a01e62027b12c0d788c8754ee1d8f27b0998dbd6d0e87cda33d6b", "8decdabb0f925b8d855b3a7c1ba3b6b6c5acb4b96959531bf33b0abb7d6739a3", "1fc915103a7c6500d346efebc77f7f54b7563d14ebf7ff2dac780323cefff973", "17ff22b8b55db68f6efae66a92dbfcdb6c690a9124dd5ca6ea79b849e05d3d19", "47711262e01d8f2dde7f9e47babfafd90e572c2e28b47852ce2fc51b04ec9227", "4ffddeaf9497b97a5734d4d820e313c53c262f19072b9c57d9f04a4d2bc0174a"},
				"Access":       {"6c5b4b94580b7b364c8e6612105486a8c819757668a110702f4fc97acbf97a21", "49f21fbf32c0b81db03f397c385548aebf0cd01e9413658e6bd4990b5906758b"},
				"Registry":     {"7f5a7f53f3eb8e3173f8254d03fd6bbce337640f6181e180c9a7b923e5cccb4b", "f7fa319977e674b6d9b2ac097fd3a4256f3c080517ba0852846732cc654957bb"},
				"Users":        {"8cd1829b31c940b8da431adf30d013c4c08f681c6bd50853c1d518645fac9859"},
				"Resources":    {"f278b8ae83b6738cad0168e2a6bf50e9b0cd4e8a765adafa09dd0bb9c8caf1b2", "5186cd9a4f162ecccb19318ea842c614bc11f4336ad965e991ba3ecbb268a210"},
				"Network":      {"4e16ccd9ef2ef4d9832e0e83bb36fc0393d70d77c03ada14dd995a506fa81915", "8948e2760b1addb5b1da3794c9a3134dd212ff17faf8e67d6f3558653ed77141", "3dbb9962e8faf7a714fcf36bf22620fbdf3e0937a99b28f5b9a163f4c082eb81"},
				"Home":         {"41d2dd82e1f00353eee31c703524c969444952753e496169a8439fdb8780b416", "9a3301a4fb0e488e293284eb33271faf79763834c23eb329196118dcb57355df", "61a02e69804c376be2ae827b92def71e6cf0a6acacd2a5b75b12b9221dee737f", "75c3bdb7fe7eeabe29f30daa343aa63690a60ded88b3b82070685f208feabe8c", "8875053f93a385a47ce9e42dadf744bc0148120ac80b049af50f87981c72ad2f", "77a2697d4b6dc2ec0138dc39c6f083ccaaa4de1dbb5e8dc5e354aaf78d8b1aeb", "a543c5db2d160ec9cf036f355a850a07fa4617c288e478d92857edc095378cf5", "3f1a5dcaf3bf62ec01a6b91cf113d9f7d4eab9f004e7b0b09dd256345fb96424"},
				"Publication":  {"6c9e44ee277a6da95498e5b737612f0b2f33126027d0cb681c4254f27fcdb7e0", "b305a211d7c7d40c45f8b85ef8a8cc06bd0ce8127037afd7a3be7ce1709637cb", "b02b55c4b210b0fc255330e0559ab90814be7cd853cf84332f7ac1f21b63338b", "4d74df4f492783f459e4366d3bdd147dad8682189bd7ba69f8454ecdc5745d83"},
				"Deployment":   {"a4a3acbf8c1dc29a2cc9d2227f5e0f0ee9ccbce77c71973eae9c8c40da6b54d5", "4d825b88768201019e467c0a4f85873370e50a6d6c4ca26138db1af6d618bb32", "fc1d8daab6379459917375d2723e11a5a584dd1158297b53359ea40ed949fc04", "896e68abbaeed4f86ebdc8eafd3264865e867732aa81d89ae8038e74350bd30d"},
			}
			if string(raw) != string(current.Content) && slices.Contains(original[name], fmt.Sprintf("%x", sha256.Sum256(current.Content))) {
				err = a.Call("PATCH", page, body, nil)
			}
		}
		if err != nil {
			return fmt.Errorf("wiki %s: %w", name, err)
		}
	}
	return nil
}
