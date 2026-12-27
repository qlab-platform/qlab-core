package approvals

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/identity"
)

type Revision struct {
	SHA, Ref string
	Repo     struct{ ID int64 }
}
type Pull struct {
	State, Title string
	Merged       bool
	Number       int
	Head, Base   Revision
	Draft        bool
	MergeBase    string `json:"merge_base"`
}

// Only comments from the automation account can attest to an Authelia login.
// Bind them to this repository, PR and both revisions.
func approvalPrefix(tenant string, pr Pull) string {
	return fmt.Sprintf("QLab Apps · Approve & Merge · %s/deployments#%d · %s → %s · ", tenant, pr.Number, pr.Head.SHA, pr.Base.SHA)
}

// Bind the identity even if a repository moderator edits the bot comment.
func Body(key, tenant string, pr Pull, user string) string {
	body := approvalPrefix(tenant, pr) + user
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(body))
	return body + fmt.Sprintf("\n\n<!-- qlab-approval %x -->", mac.Sum(nil))
}
func Approver(key, tenant string, pr Pull, body string) string {
	first, _, _ := strings.Cut(body, "\n")
	user, ok := strings.CutPrefix(first, approvalPrefix(tenant, pr))
	if !ok || user == identity.Bot || !identity.Login.MatchString(user) || !hmac.Equal([]byte(body), []byte(Body(key, tenant, pr, user))) {
		return ""
	}
	return user
}
