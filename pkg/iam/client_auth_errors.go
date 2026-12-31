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

package iam

import (
	"context"
	"errors"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// appRecordCorruptError reports a stored application record that does not
// decode. It is the client's record that is broken, not the store, so client
// authentication treats it like an unknown client: one derivation, then
// invalid_client.
type appRecordCorruptError struct {
	ClientID string
	Cause    error
}

// Error implements the error interface. It names the client id, never a secret.
func (e *appRecordCorruptError) Error() string {
	return "application record for client " + e.ClientID + " does not decode: " + errString(e.Cause)
}

// Unwrap returns the decode failure.
func (e *appRecordCorruptError) Unwrap() error { return e.Cause }

// clientStoreUnavailableError reports that client authentication could not
// read the client's record because the store failed. It says nothing about
// the client, so the token endpoint answers server_error, not invalid_client.
type clientStoreUnavailableError struct {
	ClientID string
	Cause    error
}

// Error implements the error interface. It names the client id, never a secret.
func (e *clientStoreUnavailableError) Error() string {
	return "client store unavailable while authenticating client " + e.ClientID + ": " + errString(e.Cause)
}

// Unwrap returns the store failure.
func (e *clientStoreUnavailableError) Unwrap() error { return e.Cause }

// isClientCredentialRefusal reports whether err says the presented client
// credentials cannot be valid: no such client, a record that does not decode,
// or a stored secret that must be rotated. Any other error, a failed key
// derivation among them, says nothing about the credentials.
func isClientCredentialRefusal(err error) bool {
	return dberrors.IsNotFound(err) ||
		errors.As(err, new(*appRecordCorruptError)) ||
		errors.Is(err, ErrSecretRotationRequired)
}

// clientAuthUnavailable reports whether err says the client could not be
// checked at all, because its record could not be read or the key derivation
// failed.
func clientAuthUnavailable(err error) bool {
	return errors.As(err, new(*clientStoreUnavailableError)) || errors.As(err, new(*secretDerivationError))
}

// clientCheckError is the error of a credential check that could not be made.
// A finished context and an empty secret are returned as they are; everything
// else is a failed key derivation or a store that could not be read.
func clientCheckError(clientID string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrSecretEmpty) {
		return err
	}
	if !clientAuthUnavailable(err) {
		err = &clientStoreUnavailableError{ClientID: clientID, Cause: err}
	}
	return dberrors.Wrap(err, dberrors.ErrUnavailable, "iam.app.validate_credentials")
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// clientAuthOAuthError is the OAuth error for a failed client authentication:
// server_error when the client store could not be read or the key derivation
// failed, so a client is never told its credentials are wrong during an outage,
// and invalid_client for every client-attributable failure (unknown, corrupt,
// empty, mismatched or rotation-required), which stay indistinguishable from
// each other.
func clientAuthOAuthError(err error) *OAuthError {
	if clientAuthUnavailable(err) {
		return NewOAuthError(ErrOAuthServerError, "client authentication is temporarily unavailable")
	}
	return NewOAuthError(ErrOAuthInvalidClient, "client authentication failed")
}

// clientLoadOAuthError is the OAuth error for a failed read of a client that
// has already authenticated: invalid_client when the record is gone or does
// not decode, server_error when the store could not be read.
func clientLoadOAuthError(err error) *OAuthError {
	if dberrors.IsNotFound(err) || errors.As(err, new(*appRecordCorruptError)) {
		return NewOAuthError(ErrOAuthInvalidClient, "invalid client")
	}
	return NewOAuthError(ErrOAuthServerError, "failed to load client")
}
