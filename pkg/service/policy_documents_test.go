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

package service

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

type stubPolicyDocuments struct{}

func (stubPolicyDocuments) Put(context.Context, string, policy.Document) (policy.SignedDocument, error) {
	return policy.SignedDocument{}, nil
}

func (stubPolicyDocuments) Get(context.Context, string, policy.Kind, string) (policy.Document, error) {
	return policy.Document{}, nil
}

func TestPolicyDocumentService_SetThenGet(t *testing.T) {
	s := &quicBaaS{}
	if s.PolicyDocuments() != nil {
		t.Fatal("a facade without a mounted service must answer nil")
	}
	stub := stubPolicyDocuments{}
	s.SetPolicyDocumentService(stub)
	if got := s.PolicyDocuments(); got != stub {
		t.Errorf("PolicyDocuments() = %v, want the mounted service", got)
	}
}
