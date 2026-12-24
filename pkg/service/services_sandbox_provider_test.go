// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package service

import (
	stderrors "errors"
	"fmt"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// TestServicesService_NoSandboxProviderIsAPrecondition: a confidential-vm
// unit on a node without a sandbox provider for it is a failed precondition
// of the node, and the coded error still matches the plane's sentinel.
func TestServicesService_NoSandboxProviderIsAPrecondition(t *testing.T) {
	h := newServicesHarness(t)
	h.launcher.err = fmt.Errorf("launch acme/web: %w", serviceplane.ErrSandboxProvider)
	_, err := h.svc.Deploy(in("acme"), h.signed(t, "acme", "web"))
	wantCode(t, err, errors.ErrPreconditionFailed)
	if !stderrors.Is(err, serviceplane.ErrSandboxProvider) {
		t.Fatalf("error = %v, want it to match ErrSandboxProvider", err)
	}
}
