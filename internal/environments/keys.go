package environments

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"filippo.io/age"

	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
	"github.com/qlab-platform/qlab-core/internal/state"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
)

// EnsureKeys refuses to replace a lost key when encrypted files exist.
func EnsureKeys(tenants []string, snapshot func(string) (string, forgejo.Tree, error)) error {
	for _, t := range tenants {
		if !endpoints.Name.MatchString(t) {
			return errors.New("invalid tenant")
		}
		if _, err := Identity(t); os.IsNotExist(err) {
			_, files, e := snapshot(t)
			if e != nil {
				return e
			}
			for path := range files {
				if strings.HasPrefix(path, "secrets/") {
					return fmt.Errorf("restore age key for %s", t)
				}
			}
			key, e := age.GenerateX25519Identity()
			if e != nil {
				return e
			}
			if e = state.Save(KeyPath(t), []byte(key.String()+"\n")); e != nil {
				return e
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}
