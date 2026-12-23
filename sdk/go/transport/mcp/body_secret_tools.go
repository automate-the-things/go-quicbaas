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

package mcp

// bodySecretTools are the MCP tools whose arguments carry a secret: a
// password, a token, a one-time code, a passkey assertion, an unseal share.
// callToolDecoded and callToolText mark the request context of a call to one
// of them (bodysecret.With), so the shared credential policy refuses it over
// plain http without WithInsecurePlaintextCredentials and refuses its
// redirect to http or another host, as it does for a credential header
// (#3153). SDK service names are built with ToolName, so a name here cannot
// drift from the one that is sent.
var bodySecretTools = func() map[string]bool {
	set := map[string]bool{}
	add := func(names ...string) {
		for _, n := range names {
			set[n] = true
		}
	}
	sdk := func(service string, methods ...string) {
		for _, m := range methods {
			add(ToolName(service, m))
		}
	}

	// Login and tokens: authenticate sends the password to quicbaas_login;
	// the auth client's verbs carry a password, a signed challenge, a
	// refresh token or the token under inspection.
	add("quicbaas_login")
	sdk("quicbaas.Auth", "Login", "FinishLogin", "RefreshToken", "ValidateToken", "IntrospectToken")

	// MFA: one-time codes, backup codes and the session token of a
	// challenge, in the MCP spellings and the REST ones.
	sdk("quicbaas.IAM.MFA",
		"CompleteMFAEnrollment", "BeginMFAChallenge", "VerifyMFAChallenge", "VerifyBackupCode",
		"CompleteEnrollment", "BeginChallenge", "VerifyChallenge")

	// Identity link and federation: a provider token or auth code, and a
	// provider's client secret.
	sdk("quicbaas.IAM.Identity", "LinkIdentity")
	sdk("quicbaas.IAM.Federation", "CreateProvider", "UpdateProvider", "HandleCallback", "LinkAccount")

	// Invites: every call carries the one-time invite token.
	sdk("quicbaas.IAM.Invite", "GetInvite", "ActivateFIDO2Begin", "ActivateFIDO2Finish", "ActivatePIV")

	// Passkey completion: the session id and the assertion or attestation,
	// and the login token in the answer.
	add(fido2MethodTools["FinishAuthentication"], fido2MethodTools["FinishRegistration"])

	// Barrier: PINs, unseal and recovery shares, the root token.
	add("qrdb_barrier_initialize",
		"qrdb_barrier_unseal",
		"qrdb_barrier_shamir_unseal_share",
		"qrdb_barrier_shamir_unseal_shares",
		"qrdb_barrier_recovery_recover",
		"qrdb_barrier_root_token",
		"qrdb_barrier_enable_encryption",
		"qrdb_barrier_share_claim_complete",
		"qrdb_barrier_recovery_share_claim_complete")

	// Ceremony: unseal shares and claimed shares.
	add("qrdb_ceremony_submit_unseal_share",
		"qrdb_ceremony_complete_claim_share",
		"qrdb_ceremony_claim_share_complete")

	// Credentials: the stored value.
	add("qrdb_credential_submit", "qrdb_credential_store", "qrdb_credential_rotate")

	return set
}()
