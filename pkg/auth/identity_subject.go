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
	"strconv"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A verified qrdbsdk.Identity names its caller in Subject:
//
//   - an identity qrdb resolved to a user account (mTLS, or a bearer that went
//     through qrdb's middleware) carries the account's id in UserID, that id in
//     decimal in Subject, and the account's current username in Username. qrdb
//     sets the three together, from the user record.
//   - a bearer identity a quicbaas authenticator built, before qrdb resolves
//     it, carries the token's sub claim in Subject: the email or username the
//     login ceremony authenticated.
//   - an identity that resolved to no account carries the name its credential
//     presented.
//
// A username may be all digits, so Subject alone is never read as a user ID.
// A token also carries the user's qrdb ID in its signed uid claim; each
// quicbaas bearer authenticator marks the identity it builds with
// MarkTokenSubject, recording that uid, and SubjectFromIdentity surfaces it as
// Subject.UserID. An unmarked identity is qrdb's own, and its UserID is the
// account qrdb resolved.

// identityUserIDKey is the Identity.Metadata key of the mark. Its presence
// says a quicbaas token authenticated the caller; its value is the token's
// verified uid claim in decimal, empty when the token carried none (qrdb's
// Metadata holds strings only). It is namespaced so a metadata entry qrdb
// sets cannot collide with it.
const identityUserIDKey = "quicbaas.user_id"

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
// is authenticated.
//
// UserID is the recorded uid of an identity marked by MarkTokenSubject, and the
// account qrdb resolved for any other. A mark without a uid is a service token:
// it names no account, whatever account its name also matches. Username is the
// resolved account's username, or Subject when the identity carries none for
// UserID. IDKind is SubjectIDUserID when Subject is that account's id;
// otherwise a token's sub is classified by SubjectIDKindOf and any other
// Subject is a username.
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
	} else {
		subject.UserID = identity.UserID
	}
	if subject.UserID == 0 || subject.UserID != identity.UserID {
		return subject
	}
	if identity.Username != "" {
		subject.Username = identity.Username
	}
	if identity.Subject == strconv.FormatUint(identity.UserID, 10) {
		subject.IDKind = interfaces.SubjectIDUserID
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
