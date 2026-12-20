//go:build kubernetes

package kubernetes

// Enabled is true: this build carries the `kubernetes` build tag, so the CRI
// endpoint and the Kubernetes adapters are compiled in.
const Enabled = true
