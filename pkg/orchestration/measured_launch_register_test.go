// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package orchestration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"testing"
)

// TestMeasuredLaunch_ExtendsOneRegisterOnce states that a measured launch
// makes one extend, into the launch register, and that no other register of
// the host changes: not at the launch, and not when the container stops.
func TestMeasuredLaunch_ExtendsOneRegisterOnce(t *testing.T) {
	// The TCG PC Client register range, 0 to 23.
	const registers = 24

	launches := map[string]func(context.Context, *TPMAttestingRuntime, *ContainerSpec) error{
		"Run": func(ctx context.Context, rt *TPMAttestingRuntime, spec *ContainerSpec) error {
			id, err := rt.Run(ctx, spec)
			if err != nil {
				return err
			}
			return rt.Stop(ctx, id)
		},
		"RunInteractive": func(ctx context.Context, rt *TPMAttestingRuntime, spec *ContainerSpec) error {
			_, err := rt.RunInteractive(ctx, spec)
			return err
		},
	}
	tests := []struct {
		name     string
		specPCR  int
		register uint32
	}{
		{name: "DefaultRegister", register: uint32(MeasurementPCRDefault)},
		{name: "RegisterOfTheSpec", specPCR: 12, register: 12},
	}

	for _, tt := range tests {
		for launchName, launch := range launches {
			t.Run(tt.name+"/"+launchName, func(t *testing.T) {
				spec := &ContainerSpec{
					Image:           "alpine@" + testDigest,
					TrustLevel:      TrustLevelMeasured,
					ImageSignature:  testImageSignature(),
					MeasurementPCR:  tt.specPCR,
					ReferenceValues: "golden",
				}
				measurement, err := LaunchMeasurement(spec)
				if err != nil {
					t.Fatalf("LaunchMeasurement: %v", err)
				}
				tpm := newFakeHostTPM()
				rt, base := newAttestingTestRuntime(t, tpm, measuredReference(t, spec))

				if err := launch(t.Context(), rt, spec); err != nil {
					t.Fatalf("launch: %v", err)
				}

				if base.launchCount() != 1 {
					t.Fatalf("base runtime launch count = %d, want 1", base.launchCount())
				}
				if tpm.extendCalls != 1 {
					t.Fatalf("extend count = %d, want 1", tpm.extendCalls)
				}
				zero := make([]byte, sha256.Size)
				for index := range uint32(registers) {
					want := zero
					if index == tt.register {
						want = expectedExtend(zero, measurement)
					}
					if got := tpm.pcr(index); !bytes.Equal(got, want) {
						t.Errorf("register %d = %x, want %x", index, got, want)
					}
				}
			})
		}
	}
}
