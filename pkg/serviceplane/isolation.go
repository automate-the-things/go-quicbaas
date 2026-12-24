// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package serviceplane

// IsolationClass is the isolation a unit runs in.
type IsolationClass string

const (
	// IsolationNode runs the unit on the node's own container engine. It is
	// the class of a manifest that names none.
	IsolationNode IsolationClass = "node"
	// IsolationConfidentialVM runs the unit in a confidential VM of its own.
	IsolationConfidentialVM IsolationClass = "confidential-vm"
)

// The Confidential Containers runtime class names accepted as aliases of
// IsolationConfidentialVM. An alias does not select a platform.
const (
	// isolationKataSNP is the runtime class name for SEV-SNP guests.
	isolationKataSNP IsolationClass = "kata-qemu-snp"
	// isolationKataTDX is the runtime class name for TDX guests.
	isolationKataTDX IsolationClass = "kata-qemu-tdx"
)

// ResolveIsolationClass answers the class c names: IsolationNode when c is
// empty, and IsolationConfidentialVM for its aliases. The match is exact; any
// other value is a ManifestError on isolationClass.
func ResolveIsolationClass(c IsolationClass) (IsolationClass, error) {
	switch c {
	case "", IsolationNode:
		return IsolationNode, nil
	case IsolationConfidentialVM, isolationKataSNP, isolationKataTDX:
		return IsolationConfidentialVM, nil
	default:
		return "", &ManifestError{Field: "isolationClass", Reason: "must be node or confidential-vm, or the alias kata-qemu-snp or kata-qemu-tdx"}
	}
}
