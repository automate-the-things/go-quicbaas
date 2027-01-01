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

package identityauthz

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// recordingAuthorizer records the identity it was asked about.
type recordingAuthorizer struct {
	asked *qrdbsdk.Identity
	err   error
}

func (r *recordingAuthorizer) AuthorizeIdentity(_ context.Context, identity *qrdbsdk.Identity, _, _ string) error {
	r.asked = identity
	return r.err
}

// TestAsk proves the authorizer gets the caller's own identity and its answer
// is the answer.
func TestAsk(t *testing.T) {
	identity := &qrdbsdk.Identity{Subject: "svc"}
	for _, want := range []error{nil, errors.New("denied")} {
		authorizer := &recordingAuthorizer{err: want}
		if err := Ask(context.Background(), authorizer, identity, "tenants", "read"); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
		if authorizer.asked != identity {
			t.Errorf("the authorizer was asked about %+v, want the caller's identity", authorizer.asked)
		}
	}
}

// TestAsk_RefusesWhatItCannotDecide proves a part that cannot decide for an
// identity, and a caller without a subject, are refused with their typed
// errors.
func TestAsk_RefusesWhatItCannotDecide(t *testing.T) {
	for name, next := range map[string]any{"none": nil, "no authorizer for identities": struct{}{}} {
		err := Ask(context.Background(), next, &qrdbsdk.Identity{Subject: "svc"}, "tenants", "read")
		var unavailable *UnavailableError
		if !errors.As(err, &unavailable) || err.Error() == "" {
			t.Errorf("%s: got %v, want UnavailableError", name, err)
		}
	}
	for name, identity := range map[string]*qrdbsdk.Identity{"nil": nil, "empty subject": {ScopePermissions: []string{"tenants:read"}}} {
		authorizer := &recordingAuthorizer{}
		err := Ask(context.Background(), authorizer, identity, "tenants", "read")
		var required *RequiredError
		if !errors.As(err, &required) || err.Error() == "" || authorizer.asked != nil {
			t.Errorf("%s: got %v, asked %v, want RequiredError and no question", name, err, authorizer.asked)
		}
	}
}
