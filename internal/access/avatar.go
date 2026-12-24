package access

import (
	"crypto/md5"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed administrator.png
var administratorPNG []byte

// Forgejo 17 keys the generated identicon by normalized email. This is a
// storage filename, not a credential. User uploads have separate filenames.
func avatarName(domain string) string {
	return fmt.Sprintf("%x", md5.Sum([]byte("administrator@"+strings.ToLower(domain))))
}

// Preseed the PVC before enabling OIDC. GenerateRandomAvatar keeps an existing
// file. Never replace a file or restore a default removed by the user.
func seedAvatar(domain string) error {
	done, err := kubectl(nil, "-n", "qlab-git", "exec", "deploy/forgejo", "-c", "forgejo", "--", "sh", "-ec", "if test -f /var/lib/gitea/data/.qlab-avatar-seeded; then echo done; fi")
	if err != nil || len(done) > 0 {
		return err
	}
	_, err = kubectl(administratorPNG, "-n", "qlab-git", "exec", "-i", "deploy/forgejo", "-c", "forgejo", "--", "sh", "-ec", `
 cd /var/lib/gitea/data
 mkdir -p avatars
 tmp=$(mktemp .admin-avatar.XXXXXX)
 trap 'rm -f "$tmp"' EXIT
 cat > "$tmp"
 test "$(wc -c < "$tmp")" -eq "$2"
 if [ ! -e .qlab-avatar-seeded ]; then
   if [ ! -e "avatars/$1" ]; then
     chmod 644 "$tmp"
     ln "$tmp" "avatars/$1"
   fi
   touch .qlab-avatar-seeded
 fi
`, "sh", avatarName(domain), fmt.Sprint(len(administratorPNG)))
	return err
}
