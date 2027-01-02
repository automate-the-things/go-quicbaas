// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

// Package volume holds the records of the volume service: a tenant's volume
// and, beside it, the volume's one attachment. Both are in the tenant's own
// store.
package volume

import (
	"fmt"

	xkms "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// Spec is what a caller declares when it creates a volume.
type Spec struct {
	// Name identifies the volume within its tenant.
	Name string `json:"name"`
	// SizeBytes is the usable capacity.
	SizeBytes int64 `json:"size_bytes"`
	// Class is the storage class; empty means the provider's own.
	Class string `json:"class,omitempty"`
	// Cipher is the identifier of the algorithm that encrypts the volume.
	// go-xkms decides whether it is known.
	Cipher string `json:"cipher"`
	// Integrity is the identifier of the volume's integrity mode. It is
	// recorded as named: go-xkms has no check for one.
	Integrity string `json:"integrity"`
	// Replicas is the number of copies; zero means the provider's natural
	// count.
	Replicas int `json:"replicas,omitempty"`
}

// Volume is the stored record of a volume.
type Volume struct {
	Spec

	// Tenant owns the volume. It comes from the creator's verified identity.
	Tenant string `json:"tenant"`
	// Writer is the writer class that manages the volume.
	Writer writerclass.Record `json:"writer"`
}

// Attachment is the stored record of a volume's attachment. A volume has at
// most one.
type Attachment struct {
	// Volume is the name of the attached volume.
	Volume string `json:"volume"`
	// Node is the node the volume is attached on.
	Node string `json:"node"`
	// Holder is the workload that holds the volume on that node.
	Holder string `json:"holder"`
	// Fenced reports that the device's reads and writes are stopped.
	Fenced bool `json:"fenced"`
}

// validate checks the declared fields. The name, the size and the replicas
// follow the rules of the claim the volume is attached by.
func (s Spec) validate() error {
	claim := orchestration.VolumeClaim{Name: s.Name, SizeBytes: s.SizeBytes, Replicas: s.Replicas}
	if err := claim.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if s.Cipher == "" {
		return fmt.Errorf("%w: cipher", ErrAlgorithmRequired)
	}
	if !xkms.SymmetricAlgorithm(s.Cipher).IsValid() {
		return fmt.Errorf("%w: cipher %q", ErrUnknownAlgorithm, s.Cipher)
	}
	if s.Integrity == "" {
		return fmt.Errorf("%w: integrity", ErrAlgorithmRequired)
	}
	return nil
}
