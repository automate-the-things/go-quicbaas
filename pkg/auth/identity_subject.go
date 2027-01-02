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

package auth

import (
	"context"
	"maps"
	"strconv"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A verified qrdbsdk.Identity names its caller in Subject, and that string is
// whatever the caller logged in with:
//
//   - mTLS: qrdb resolves the client certificate's SPKI binding to the user and
//     sets Subject to that user's USERNAME (an administrator is "admin").
//   - a bearer token quicbaas issued (REST and MCP bearer authenticators, the
//     OIDC session issuer, the platform bearer): Subject is the token's sub
//     claim, the email or username the login ceremony authenticated.
//
// Neither is the account's immutable key, and a username may be all digits,
// so Subject is never read as a user ID. A token also carries the user's qrdb
// ID in its signed uid claim; each quicbaas bearer authenticator marks the
// identity it builds with MarkTokenIdentity, recording that uid, and
// SubjectFromIdentity surfaces it as Subject.UserID. An unmarked identity is
// qrdb's own, whose Subject is a username.

// identityUserIDKey is the Identity.Metadata key of the mark. Its presence
// says a quicbaas token authenticated the caller; its value is the token's
// verified uid claim in decimal, empty when the token carried none (qrdb's
// Metadata holds strings only). It is namespaced so a metadata entry qrdb
// sets cannot collide with it.
const identityUserIDKey = identityKeyPrefix + "user_id"

// identityKeyPrefix is the namespace of the entries go-quicbaas itself writes
// into an identity's maps. No token claim is copied under it.
const identityKeyPrefix = "quicbaas."

// identityAuthSourceKey and identityAuthSource mark, in Identity.Attributes,
// an identity a platform token authenticated. go-qrdb turns an empty attribute
// map into a namespace in which every attribute counts as present, so without
// a constant entry a policy that denies on a missing user attribute would not
// refuse a caller who has none. The key is namespaced, so it does not replace
// an attribute an administrator stored.
const (
	identityAuthSourceKey = identityKeyPrefix + "auth_source"
	identityAuthSource    = "platform_token"
)

// MarkTokenSubject records on identity that its Subject is the sub of a token
// quicbaas issued, and that userID (the token's verified uid claim, zero when it
// carried none) names the caller's account. It returns identity for use in a return
// statement; a nil identity is returned unchanged.
func MarkTokenSubject(identity *qrdbsdk.Identity, userID uint64) *qrdbsdk.Identity {
	if identity == nil {
		return nil
	}
	if identity.Metadata == nil {
		identity.Metadata = make(map[string]string, 1)
	}
	identity.Metadata[identityUserIDKey] = ""
	if userID != 0 {
		identity.Metadata[identityUserIDKey] = strconv.FormatUint(userID, 10)
	}
	return identity
}

// MarkTokenIdentity records on identity the verified login claims of the token
// that authenticated it (auth_method, attest_level and the like, keyed by claim
// name) in Metadata, where policies select on them, and marks its subject as
// MarkTokenSubject does. The mark is set last, and a claim under the
// "quicbaas." namespace is not copied, so no claim can stand in for an entry
// go-quicbaas sets. claims is not changed. It returns identity; a nil identity
// is returned unchanged.
func MarkTokenIdentity(identity *qrdbsdk.Identity, userID uint64, claims map[string]string) *qrdbsdk.Identity {
	if identity == nil {
		return nil
	}
	if identity.Metadata == nil {
		identity.Metadata = make(map[string]string, len(claims)+1)
	}
	for name, value := range claims {
		if !strings.HasPrefix(name, identityKeyPrefix) {
			identity.Metadata[name] = value
		}
	}
	return MarkTokenSubject(identity, userID)
}

// WithTokenAttributes returns a copy of identity whose Attributes are a copy of
// attributes and the constant platform-token entry, so the map is never empty.
// The entry is set last. Neither identity nor attributes is changed; a nil
// identity stays nil.
func WithTokenAttributes(identity *qrdbsdk.Identity, attributes map[string]string) *qrdbsdk.Identity {
	if identity == nil {
		return nil
	}
	marked := make(map[string]string, len(attributes)+1)
	maps.Copy(marked, attributes)
	marked[identityAuthSourceKey] = identityAuthSource
	cp := *identity
	cp.Attributes = marked
	return &cp
}

// IsTokenSubject reports whether identity was authenticated by a quicbaas
// bearer token, that is whether MarkTokenSubject marked it (with any user
// id, including none). A go-qrdb certificate identity carries no mark.
func IsTokenSubject(identity *qrdbsdk.Identity) bool {
	if identity == nil {
		return false
	}
	_, ok := identity.Metadata[identityUserIDKey]
	return ok
}

// IsUnboundTokenSubject reports whether identity was authenticated by a
// quicbaas bearer token that carried no verified uid: a service token. Its
// Subject is a client name, not proof of an account, even when it equals a
// username or email in the tenant, so it never stands for a user: not as
// self, and not as the actor an audit event records.
func IsUnboundTokenSubject(identity *qrdbsdk.Identity) bool {
	return IsTokenSubject(identity) && SubjectFromIdentity(identity).UserID == 0
}

// SubjectIDKindOf classifies a token's sub the way the login ceremony keyed
// it: an email when it contains "@", which iam's username rule does not
// admit, and a username otherwise. It never answers SubjectIDUserID, because
// a login name is not proof of an account ID.
func SubjectIDKindOf(sub string) interfaces.SubjectIDKind {
	if strings.Contains(sub, "@") {
		return interfaces.SubjectIDEmail
	}
	return interfaces.SubjectIDUsername
}

// SubjectFromIdentity projects a verified qrdb identity onto the authenticated
// Subject the service layer reads. The identity came from
// qrdbsdk.IdentityFromContext, so qrdb has already verified it and the subject
// is authenticated. For an identity marked by MarkTokenSubject, IDKind
// classifies the sub by SubjectIDKindOf and UserID is the recorded uid; every
// other identity is qrdb's own and its Subject is a username.
func SubjectFromIdentity(identity *qrdbsdk.Identity) interfaces.Subject {
	subject := interfaces.Subject{
		ID:            identity.Subject,
		Username:      identity.Subject,
		TenantID:      identity.TenantID,
		Roles:         identity.Roles,
		Authenticated: true,
		IDKind:        interfaces.SubjectIDUsername,
	}
	if mark, fromToken := identity.Metadata[identityUserIDKey]; fromToken {
		subject.IDKind = SubjectIDKindOf(identity.Subject)
		// Only MarkTokenSubject writes the mark, so it is empty or decimal. A
		// value that does not parse names no account and leaves UserID zero.
		if userID, err := strconv.ParseUint(mark, 10, 64); err == nil {
			subject.UserID = userID
		}
	}
	return subject
}

// ContextWithIdentitySubject projects the verified qrdb identity the unified
// server bound to ctx onto the quicbaas principal contract: the Subject
// SubjectFromIdentity builds, and the identity's tenant. A context without a
// qrdb identity is returned unchanged, so a service that needs a principal
// still refuses it.
func ContextWithIdentitySubject(ctx context.Context) context.Context {
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity == nil {
		return ctx
	}
	ctx = SubjectIntoContext(ctx, SubjectFromIdentity(identity))
	if identity.TenantID != "" {
		ctx = tenantctx.WithTenant(ctx, identity.TenantID)
	}
	return ctx
}

// IsSystemSubject reports whether an authenticated subject acts as the system
// tenant. Only a subject bound to qrdbsdk.SystemTenantID itself is system. An
// empty TenantID is a caller with no tenant binding, never the platform scope,
// even though qrdbsdk.IsSystemTenant("") is true for storage routing: an
// authenticated principal with an empty tenant never acts as system (#348).
func IsSystemSubject(subject interfaces.Subject) bool {
	return subject.TenantID == qrdbsdk.SystemTenantID
}
