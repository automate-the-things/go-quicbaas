//go:build !kubernetes

package kubernetes

// Enabled is false: this build lacks the `kubernetes` build tag (the
// default), so every Kubernetes component is a stub whose Require call
// returns a *NotBuiltError.
const Enabled = false
