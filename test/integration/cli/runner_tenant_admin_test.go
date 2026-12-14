//go:build integration

package cli

import "testing"

// TestEndsTenantAdminSessions: the transport subtests of one test share one
// tenant admin bearer, so a command that may revoke it must be recognised
// and nothing else may drop it (each extra login is a replicated write).
func TestEndsTenantAdminSessions(t *testing.T) {
	cases := map[string]struct {
		args []string
		want bool
	}{
		"session revoke":     {args: []string{"iam", "session", "revoke", "s1", "--tenant", "t", "--yes"}, want: true},
		"session revoke-all": {args: []string{"iam", "session", "revoke-all", "--tenant", "t", "--yes"}, want: true},
		"logout":             {args: []string{"auth", "logout"}, want: true},
		"session list":       {args: []string{"iam", "session", "list", "--tenant", "t"}},
		"ca revoke":          {args: []string{"ca", "revoke", "abc"}},
		"account revoke":     {args: []string{"account", "revoke", "a1"}},
		"trailing session":   {args: []string{"iam", "session"}},
		"empty":              {},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := endsTenantAdminSessions(tc.args); got != tc.want {
				t.Errorf("endsTenantAdminSessions(%q) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}
