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
	"context"
	"strconv"
	"time"
)

// KeyUseResourceType is the audit resource type of a KMS key.
const KeyUseResourceType = "kms_key"

// KeyUseDetailKeyVersion is the audit detail that holds the key version, in
// decimal. It is absent when the use ended before a version was known.
const KeyUseDetailKeyVersion = "key_version"

// KeyUse describes one use of a KMS key. It has no field for key material,
// plaintext, ciphertext, or an error text that might quote one.
type KeyUse struct {
	// Actor is who used the key; nil when the caller was not authenticated.
	Actor *AuditActor
	// TenantID is the tenant that owns the key.
	TenantID string
	// KeyID is the key's ID inside its tenant.
	KeyID string
	// KeyVersion is the version used; 0 when it is not known.
	KeyVersion uint64
	// Operation is what the key was used for, such as "encrypt" or "sign".
	Operation string
	// Outcome is success, failure, or denied for a refused use.
	Outcome AuditOutcome
	// IPAddress is the caller's address when the transport recorded one.
	IPAddress string
	// Timestamp is when the use ended; zero means now.
	Timestamp time.Time
}

// LogKeyUse writes use to the node's audit chain. Like Log, it returns an
// error when the event was not recorded.
func (l *NodeAuditLogger) LogKeyUse(ctx context.Context, use KeyUse) error {
	event := &AuditEvent{
		TenantID:  use.TenantID,
		Timestamp: use.Timestamp,
		EventType: AuditEventKeyUse,
		Category:  AuditCategorySecurity,
		Actor:     use.Actor,
		Resource:  &AuditResource{Type: KeyUseResourceType, ID: use.KeyID},
		Action:    use.Operation,
		Outcome:   use.Outcome,
		IPAddress: use.IPAddress,
	}
	if use.KeyVersion != 0 {
		event.Details = map[string]interface{}{
			KeyUseDetailKeyVersion: strconv.FormatUint(use.KeyVersion, 10),
		}
	}
	return l.Log(ctx, event)
}
