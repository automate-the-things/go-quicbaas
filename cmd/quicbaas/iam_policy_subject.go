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

package main

import (
	"encoding/json"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// parsePolicyTestSubject converts the --subject JSON of `iam policy test` into
// the subject of the decision request. Every key is handed on; a key or value
// the request cannot carry to the decision is an error, because leaving it out
// would answer for a different subject than the one given.
func parsePolicyTestSubject(subjectJSON, tenantID string) (iam.Subject, error) {
	const op = "iam.policy.test"

	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(subjectJSON), &keys); err != nil {
		return iam.Subject{}, errors.Wrapf(err, errors.ErrInvalidInput, op, "failed to parse subject JSON")
	}

	var subject iam.Subject
	for key, raw := range keys {
		var err error
		switch key {
		case "id":
			subject.ID, err = subjectString(key, raw)
		case "tenant_id":
			// The server decides for the tenant of the request.
			subject.TenantID, err = subjectString(key, raw)
			if err == nil && subject.TenantID != tenantID {
				err = errors.Newf(errors.ErrInvalidInput, op, "subject key %q must match --tenant", key)
			}
		case "roles":
			subject.Roles, err = subjectStrings(key, raw)
		case "groups":
			subject.Groups, err = subjectStrings(key, raw)
		case "attributes":
			subject.Attributes, err = subjectAttributes(key, raw)
		case "authenticated":
			// The request has no such field: its subject is an
			// authenticated one, so true is what is sent already.
			if string(raw) != "true" {
				err = errors.Newf(errors.ErrInvalidInput, op, "subject key %q can only be true", key)
			}
		default:
			err = errors.Newf(errors.ErrInvalidInput, op,
				"unknown subject key %q: use id, tenant_id, roles, groups, authenticated or attributes, and put free attributes under attributes", key)
		}
		if err != nil {
			return iam.Subject{}, err
		}
	}
	return subject, nil
}

// subjectString decodes a string value. JSON null is refused, not read as "".
func subjectString(key string, raw json.RawMessage) (string, error) {
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return "", errors.Newf(errors.ErrInvalidInput, "iam.policy.test", "subject key %q must be a string", key)
	}
	return *value, nil
}

// subjectStrings decodes a list of strings.
func subjectStrings(key string, raw json.RawMessage) ([]string, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return nil, errors.Newf(errors.ErrInvalidInput, "iam.policy.test", "subject key %q must be a list of strings", key)
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		value, err := subjectString(key, item)
		if err != nil {
			return nil, errors.Newf(errors.ErrInvalidInput, "iam.policy.test", "subject key %q must be a list of strings", key)
		}
		values = append(values, value)
	}
	return values, nil
}

// subjectAttributes decodes the free attributes. The policy engine reads only
// string attributes and passes over others, so another value is refused here.
func subjectAttributes(key string, raw json.RawMessage) (map[string]interface{}, error) {
	var items map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return nil, errors.Newf(errors.ErrInvalidInput, "iam.policy.test", "subject key %q must be an object", key)
	}
	attributes := make(map[string]interface{}, len(items))
	for name, item := range items {
		value, err := subjectString(name, item)
		if err != nil {
			return nil, errors.Newf(errors.ErrInvalidInput, "iam.policy.test", "subject attribute %q must be a string", name)
		}
		attributes[name] = value
	}
	return attributes, nil
}
