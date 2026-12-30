package forgejo

import (
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
)

type Entry struct {
	Path, Mode, Type, SHA string
	Size                  int
}
type Tree map[string]Entry

var revision = regexp.MustCompile("^[0-9a-f]{40}$")

func (a Client) Tree(path, sha string) (Tree, error) {
	var res struct {
		Tree      []Entry
		Truncated bool
		Total     int `json:"total_count"`
	}
	if !revision.MatchString(sha) {
		return nil, errors.New("invalid revision")
	}
	if err := a.Call("GET", path+"/git/trees/"+sha+"?recursive=true", nil, &res); err != nil {
		return nil, err
	}
	if res.Truncated || len(res.Tree) != res.Total {
		return nil, errors.New("incomplete tree")
	}
	files := Tree{}
	for _, f := range res.Tree {
		if f.Type == "tree" {
			continue
		}
		if f.Mode != "100644" || f.Type != "blob" || f.Size > 65536 || !revision.MatchString(f.SHA) {
			return nil, errors.New("unsupported file")
		}
		if _, found := files[f.Path]; found {
			return nil, errors.New("duplicate path")
		}
		files[f.Path] = f
	}
	return files, nil
}
func (a Client) Blob(path string, f Entry) ([]byte, error) {
	var v struct{ Content string }
	if err := a.Call("GET", path+"/git/blobs/"+f.SHA, nil, &v); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(v.Content)
}

func ValidRevision(sha string) bool { return revision.MatchString(sha) }

type Comment struct {
	Body string
	User struct{ Login string }
}

func (a Client) Comments(path string, number int, visit func(Comment)) error {
	for page := 1; ; page++ {
		var comments []Comment
		endpoint := fmt.Sprintf("%s/issues/%d/comments?limit=50", path, number)
		if page > 1 {
			endpoint += fmt.Sprintf("&page=%d", page)
		}
		if err := a.Call("GET", endpoint, nil, &comments); err != nil {
			return err
		}
		for _, comment := range comments {
			visit(comment)
		}
		if len(comments) < 50 {
			return nil
		}
	}
}
func (a Client) Merge(path string, number int, sha string) error {
	return a.Call("POST", fmt.Sprintf("%s/pulls/%d/merge", path, number), map[string]string{"Do": "fast-forward-only", "head_commit_id": sha}, nil)
}
