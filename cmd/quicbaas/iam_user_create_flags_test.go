package main

import "testing"

// user create declares no --auth-methods flag: the login method an invite
// permits is recorded at activation, and no brief adds a create-time selector.
func TestIAMUserCreate_HasNoAuthMethodsFlag(t *testing.T) {
	cmd := newIAMUserCreateCommand()
	if flag := cmd.Flags().Lookup("auth-methods"); flag != nil {
		t.Fatalf("iam user create declares --auth-methods (%q); it is not part of the CLI", flag.Usage)
	}
}
