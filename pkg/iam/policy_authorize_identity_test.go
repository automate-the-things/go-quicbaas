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
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// permissiveSubjectAuthorizer allows every subject.
type permissiveSubjectAuthorizer struct{}

func (permissiveSubjectAuthorizer) Authorize(context.Context, *Subject, string, string) error {
	return nil
}

// recordingIdentityAuthorizer records the identity it was asked about.
type recordingIdentityAuthorizer struct {
	permissiveSubjectAuthorizer
	asked *qrdbsdk.Identity
	err   error
}

func (r *recordingIdentityAuthorizer) AuthorizeIdentity(_ context.Context, identity *qrdbsdk.Identity, _, _ string) error {
	r.asked = identity
	return r.err
}

// TestPolicyEngine_AuthorizeIdentity proves the authorizer gets the caller's
// own identity and its answer is the engine's.
func TestPolicyEngine_AuthorizeIdentity(t *testing.T) {
	identity := &qrdbsdk.Identity{Subject: "svc"}
	for _, want := range []error{nil, errors.New("denied")} {
		authorizer := &recordingIdentityAuthorizer{err: want}
		engine := NewPolicyEngine(PolicyEngineOptions{RBACAuthorizer: authorizer})
		if err := engine.AuthorizeIdentity(context.Background(), identity, "tenants", "read"); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
		if authorizer.asked != identity {
			t.Errorf("the authorizer was asked about %+v, want the caller's identity", authorizer.asked)
		}
	}
}

// TestPolicyEngine_AuthorizeIdentityRefusesWhatItCannotDecide proves an engine
// without an authorizer for identities, and a caller without a subject, are
// refused with their typed errors.
func TestPolicyEngine_AuthorizeIdentityRefusesWhatItCannotDecide(t *testing.T) {
	for name, authorizer := range map[string]RBACAuthorizer{"none": nil, "subjects only": permissiveSubjectAuthorizer{}} {
		engine := NewPolicyEngine(PolicyEngineOptions{RBACAuthorizer: authorizer})
		err := engine.AuthorizeIdentity(context.Background(), &qrdbsdk.Identity{Subject: "svc"}, "tenants", "read")
		var unavailable *IdentityAuthorizerUnavailableError
		if !errors.As(err, &unavailable) {
			t.Errorf("%s: got %v, want IdentityAuthorizerUnavailableError", name, err)
		}
	}
	for name, identity := range map[string]*qrdbsdk.Identity{"nil": nil, "empty subject": {ScopePermissions: []string{"tenants:read"}}} {
		authorizer := &recordingIdentityAuthorizer{}
		engine := NewPolicyEngine(PolicyEngineOptions{RBACAuthorizer: authorizer})
		err := engine.AuthorizeIdentity(context.Background(), identity, "tenants", "read")
		var required *IdentityRequiredError
		if !errors.As(err, &required) || authorizer.asked != nil {
			t.Errorf("%s: got %v, asked %v, want IdentityRequiredError and no question", name, err, authorizer.asked)
		}
	}
}
