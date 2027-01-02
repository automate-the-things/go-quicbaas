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

package iam

import (
	stderrors "errors"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/adminlimits"
)

// checkAdminAssignmentFieldsStored refuses an admin assignment create or
// update that asks for a limit no server stores. It returns nil when there is
// none, and otherwise an AdminAssignmentFieldNotStoredError naming the fields.
func checkAdminAssignmentFieldsStored(op string, requiresMFA, requiresApproval bool, approverIDs []string, c *AdminConstraints) error {
	var fields []string
	if requiresMFA {
		fields = append(fields, "requires_mfa")
	}
	if requiresApproval {
		fields = append(fields, "requires_approval")
	}
	if len(approverIDs) > 0 {
		fields = append(fields, "approver_ids")
	}
	if _, err := adminlimits.Decode(op, c); err != nil {
		var refused *AdminAssignmentFieldNotStoredError
		if !stderrors.As(err, &refused) {
			return err
		}
		fields = append(fields, refused.Fields...)
	}
	if len(fields) == 0 {
		return nil
	}
	return &AdminAssignmentFieldNotStoredError{Fields: fields}
}
