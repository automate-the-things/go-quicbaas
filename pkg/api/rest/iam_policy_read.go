//go:build rest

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

package rest

import (
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// policyRead is the JSON shape of a stored policy in a get, list, create or
// update response: the policy view plus spec_yaml, the complete stored policy
// as YAML (base64 on the wire, as in a create or update request). gRPC and
// embedded return the same document, so a client can edit it and store it
// again.
type policyRead struct {
	iam.PolicyView
	SpecYAML []byte `json:"spec_yaml,omitempty"`
}

// newPolicyRead builds the response form of one stored policy.
func newPolicyRead(policy *iam.Policy) (policyRead, error) {
	specYAML, err := yaml.Marshal(policy)
	if err != nil {
		return policyRead{}, fmt.Errorf("spec_yaml of policy %q: %w", policy.Metadata.Name, err)
	}
	return policyRead{PolicyView: iam.NewPolicyView(policy), SpecYAML: specYAML}, nil
}

// newPolicyReads builds the entries of a policy list response.
func newPolicyReads(policies []*iam.Policy) ([]policyRead, error) {
	reads := make([]policyRead, len(policies))
	for i, policy := range policies {
		read, err := newPolicyRead(policy)
		if err != nil {
			return nil, err
		}
		reads[i] = read
	}
	return reads, nil
}
