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
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// listingFactorClient answers ListAuthFactors from a fixed listing.
type listingFactorClient struct {
	qrdbtransport.UserAuthFactorClient
	factors []qrdbtransport.AuthFactorRecord
	err     error
	nilResp bool
}

func (c *listingFactorClient) ListAuthFactors(_ context.Context, req *qrdbtransport.AuthFactorListRequest) (*qrdbtransport.AuthFactorListResponse, error) {
	if c.err != nil {
		return nil, c.err
	}
	if c.nilResp {
		return nil, nil
	}
	var out []qrdbtransport.AuthFactorRecord
	for _, f := range c.factors {
		if f.UserID == req.UserID {
			out = append(out, f)
		}
	}
	return &qrdbtransport.AuthFactorListResponse{Factors: out, Total: len(out)}, nil
}

func passkeyBrowserBody(credID []byte) []byte {
	return []byte(`{"id":"` + base64.RawURLEncoding.EncodeToString(credID) +
		`","rawId":"` + base64.RawURLEncoding.EncodeToString(credID) + `","type":"public-key"}`)
}

func fido2Factor(userID uint64, credID []byte, revoked bool) qrdbtransport.AuthFactorRecord {
	f := qrdbtransport.AuthFactorRecord{
		ID:         "factor",
		UserID:     userID,
		Type:       string(qrdbtransport.FactorTypeFIDO2),
		Credential: webAuthnFactorCredential(credID),
	}
	if revoked {
		now := time.Now()
		f.RevokedAt = &now
	}
	return f
}

// TestPasskeyLoginFactorActive covers the factor states a verified passkey
// login can meet: only an unrevoked fido2 factor of the same user, enrolled
// for the asserted credential, admits it.
func TestPasskeyLoginFactorActive(t *testing.T) {
	cred := []byte("credential-alice")
	other := []byte("credential-other")
	sdkBody, err := json.Marshal(map[string]string{"session_id": "s", "email": "a@example.com",
		"assertion_json": string(passkeyBrowserBody(cred))})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		factors []qrdbtransport.AuthFactorRecord
		body    []byte
		want    bool
	}{
		{"active factor, browser body", []qrdbtransport.AuthFactorRecord{fido2Factor(7, cred, false)}, passkeyBrowserBody(cred), true},
		{"active factor, sdk body", []qrdbtransport.AuthFactorRecord{fido2Factor(7, cred, false)}, sdkBody, true},
		{"revoked factor, credential still stored", []qrdbtransport.AuthFactorRecord{fido2Factor(7, cred, true)}, passkeyBrowserBody(cred), false},
		{"no factor", nil, passkeyBrowserBody(cred), false},
		{"factor of another credential", []qrdbtransport.AuthFactorRecord{fido2Factor(7, other, false)}, passkeyBrowserBody(cred), false},
		{"factor of another user", []qrdbtransport.AuthFactorRecord{fido2Factor(8, cred, false)}, passkeyBrowserBody(cred), false},
		{"non-fido2 factor", []qrdbtransport.AuthFactorRecord{{UserID: 7, Type: "piv", Credential: webAuthnFactorCredential(cred)}}, passkeyBrowserBody(cred), false},
		{"body without a credential", []qrdbtransport.AuthFactorRecord{fido2Factor(7, cred, false)}, []byte(`{"type":"public-key"}`), false},
		{"body that is not JSON", []qrdbtransport.AuthFactorRecord{fido2Factor(7, cred, false)}, []byte(`nope`), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := passkeyLoginFactorActive(context.Background(), &listingFactorClient{factors: tc.factors}, 7, tc.body)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("active = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestPasskeyLoginFactorActive_ListingFailureIsAnError: a factor store that
// cannot answer is an error, never an admission.
func TestPasskeyLoginFactorActive_ListingFailureIsAnError(t *testing.T) {
	cred := []byte("credential-alice")
	down := errors.New("factor store down")
	got, err := passkeyLoginFactorActive(context.Background(), &listingFactorClient{err: down}, 7, passkeyBrowserBody(cred))
	if got || !errors.Is(err, down) {
		t.Fatalf("active=%v err=%v, want false and the store error", got, err)
	}
	got, err = passkeyLoginFactorActive(context.Background(), &listingFactorClient{nilResp: true}, 7, passkeyBrowserBody(cred))
	if got || !errors.Is(err, errNoFactorListing) {
		t.Fatalf("active=%v err=%v, want false and errNoFactorListing", got, err)
	}
	var cfg *WebAuthnFactoryConfigError
	if got, err = passkeyLoginFactorActive(context.Background(), nil, 7, passkeyBrowserBody(cred)); got || !errors.As(err, &cfg) {
		t.Fatalf("nil client: active=%v err=%v", got, err)
	}
	if got, err = (*WebAuthnServiceFactory)(nil).PasskeyLoginFactorActive(context.Background(), 7, passkeyBrowserBody(cred)); got || !errors.As(err, &cfg) {
		t.Fatalf("nil factory: active=%v err=%v", got, err)
	}
}
