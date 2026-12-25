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

import (
	"encoding/json"
	"strings"
)

// bodySecretTools are the MCP tools whose arguments carry a secret: a
// password, a token, a one-time code, a passkey assertion, an unseal share,
// a secret or parameter value, a provider credential, an imported private
// key, or the configuration of a secret generator or storage backend.
// callToolDecoded and callToolText mark the request context of a call to one
// of them (bodysecret.With), and sendRPC does so for a raw tools/call
// (rawCallCarriesSecret), so the shared credential policy refuses it over
// plain http without WithInsecurePlaintextCredentials and refuses its
// redirect to http or another host, as it does for a credential header
// (#3153). SDK service names are built with ToolName, so a name here cannot
// drift from the one that is sent. A tool whose only secret is a PIN is not
// here: its SDK method has the stricter PIN guards, and its raw call is
// recognized by the PIN argument.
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
	// refresh token, an authorization code, or the token to inspect or end.
	add("quicbaas_login")
	sdk("quicbaas.Auth", "Login", "FinishLogin", "RefreshToken", "ValidateToken", "IntrospectToken",
		"Logout", "HandleFederatedCallback")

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

	// Barrier: PINs, unseal and recovery shares, the root token. The SDK no
	// longer sends qrdb_barrier_shamir_initialize; a raw call to an older
	// server can.
	add("qrdb_barrier_initialize",
		"qrdb_barrier_unseal",
		"qrdb_barrier_shamir_unseal_share",
		"qrdb_barrier_shamir_unseal_shares",
		"qrdb_barrier_shamir_seal_vote",
		"qrdb_barrier_shamir_initialize",
		"qrdb_barrier_recovery_recover",
		"qrdb_barrier_root_token",
		"qrdb_barrier_enable_encryption",
		"qrdb_barrier_share_claim_complete",
		"qrdb_barrier_recovery_share_claim_complete")

	// Ceremony: unseal shares, claimed shares and an enrolled officer's
	// share.
	add("qrdb_ceremony_submit_unseal_share",
		"qrdb_ceremony_complete_claim_share",
		"qrdb_ceremony_claim_share_complete",
		"qrdb_ceremony_enroll_external_officer")

	// Credentials: the stored value.
	add("qrdb_credential_submit", "qrdb_credential_store", "qrdb_credential_rotate")

	// Secrets and parameters: the stored value.
	sdk("quicbaas.Secrets", "Store", "Rotate")
	sdk("quicbaas.ParameterStore", "SetParameter", "SetParameters")

	// Provider accounts: the inline provider credential.
	sdk("quicbaas.Account", "Create", "RotateCredential")

	// Key import: the private key, and its passphrase.
	sdk("quicbaas.SSH", "ImportKey")
	sdk("quicbaas.KMS", "ImportKey")

	// Generator and storage backend configuration: a database or cloud
	// credential.
	sdk("quicbaas.DynamicSecrets", "CreateRole")
	sdk("quicbaas.ObjectStorageAdmin", "CreateBackend", "UpdateBackend")

	return set
}()

// rawCallCarriesSecret reports whether params, the params of a raw
// tools/call, carry a secret: the tool is one of bodySecretTools, or an
// argument is one of secretArguments. Params it cannot decode count as
// secret. It reads a copy; params is sent as the caller gave it.
func rawCallCarriesSecret(params interface{}) bool {
	encoded, err := json.Marshal(params)
	if err != nil {
		return true
	}
	var call struct {
		Name      string                     `json:"name"`
		Arguments map[string]json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(encoded, &call); err != nil {
		return true
	}
	if bodySecretTools[call.Name] {
		return true
	}
	for key := range call.Arguments {
		if secretArguments[strings.ToLower(strings.ReplaceAll(key, "_", ""))] {
			return true
		}
	}
	return false
}

// secretArguments are the argument names that carry a secret whatever tool
// takes them, lower case and without underscores: a derived tool reads
// protojson, which spells so_pin as so_pin or soPin.
var secretArguments = map[string]bool{
	"sopin":        true,
	"userpin":      true,
	"password":     true,
	"passphrase":   true,
	"refreshtoken": true,
}
