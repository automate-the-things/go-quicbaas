//go:build integration

package cli

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCommandOutput pins what runCommandAs returns: success output is
// unchanged, and a failing command shows its stderr even when it also printed
// to stdout (#3144).
func TestCommandOutput(t *testing.T) {
	failed := errors.New("exit status 1")
	tests := []struct {
		name   string
		stdout string
		stderr string
		err    error
		want   string
	}{
		{name: "success keeps stdout", stdout: "  {\"id\":\"u1\"}\n", stderr: "warning\n", want: "{\"id\":\"u1\"}"},
		{name: "success with empty stdout returns stderr", stdout: "", stderr: " done\n", want: "done"},
		{name: "failure with both returns both", stdout: "partial\n", stderr: "Error: denied\n", err: failed, want: "partial\nstderr: Error: denied"},
		{name: "failure with only stderr", stdout: "", stderr: "Error: denied\n", err: failed, want: "stderr: Error: denied"},
		{name: "failure with only stdout", stdout: "partial\n", stderr: "", err: failed, want: "partial"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, commandOutput(tt.stdout, tt.stderr, tt.err))
		})
	}
}
