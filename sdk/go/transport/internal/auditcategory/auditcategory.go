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

// Package auditcategory gives the audit service's category for an event type.
// The transports that record an SDK audit event share it, so an event has the
// same category whichever of them records it.
package auditcategory

const (
	authentication = "authentication"
	authorization  = "authorization"
	administration = "administration"
	security       = "security"
)

var byEventType = map[string]string{
	"authentication":  authentication,
	"mfa":             authentication,
	"session":         authentication,
	"authorization":   authorization,
	"policy_change":   authorization,
	"user_management": administration,
	"role_management": administration,
	"tenant":          administration,
	"application":     administration,
	"key_use":         security,
}

// ForEventType returns the category of the event type with the given name. A
// name it does not know is filed under security.
func ForEventType(eventType string) string {
	if category, ok := byEventType[eventType]; ok {
		return category
	}
	return security
}
