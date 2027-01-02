// Package account provides isolated account configuration for CLI fixtures.
package account

import (
	"os"
	"path/filepath"
	"testing"
)

// Tests setting XDG_CONFIG_HOME or HOME must never read or write credentials
// from the invoking Desktop session. Profile tests set their own synthetic values.
func init() {
	for _, key := range []string{"TIANA_CLI_HOME", "TIANA_EXPECTED_TENANT_ID"} {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
}

// CredentialPath selects a fresh XDG directory without accessing real accounts.
func CredentialPath(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	return filepath.Join(root, "tiana", "credentials.json")
}
