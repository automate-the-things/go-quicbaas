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

// Package policydocuments is the SDK client of the signed policy documents
// service (row service-policy): a document is one policy kind's spec, signed
// with the tenant's policy key through go-xkms, stored in the tenant's go-qrdb
// store and verified on every read.
package policydocuments

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// ServiceName is the transport service name the client sends on.
const ServiceName = "quicbaas.PolicyDocuments"

// PutRequest signs and stores one policy document.
type PutRequest struct {
	// TenantID names the tenant; empty means the caller's own tenant.
	TenantID string `json:"tenant_id,omitempty"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	// Version is the document version; a version lower than the stored one
	// is refused.
	Version uint64 `json:"version"`
	// Spec is the kind's JSON spec.
	Spec json.RawMessage `json:"spec"`
}

// GetRequest reads one stored document back, verified.
type GetRequest struct {
	TenantID string `json:"tenant_id,omitempty"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
}

// Document is a stored, verified policy document.
type Document struct {
	Tenant  string          `json:"tenant"`
	Kind    string          `json:"kind"`
	Name    string          `json:"name"`
	Version uint64          `json:"version"`
	Spec    json.RawMessage `json:"spec"`
	// KeyID names the signing key; set on put only.
	KeyID string `json:"key_id,omitempty"`
}

// Client is the policy documents client.
type Client interface {
	Put(ctx context.Context, req *PutRequest) (*Document, error)
	Get(ctx context.Context, req *GetRequest) (*Document, error)
}

// CapableTransport is implemented by a transport that carries the policy
// documents service. A transport without it is refused before any request.
type CapableTransport interface {
	SupportsPolicyDocuments() bool
}

type client struct {
	transport transport.Transport
}

// NewClient returns a client on t, or nil when t is nil.
func NewClient(t transport.Transport) Client {
	if t == nil {
		return nil
	}
	return &client{transport: t}
}

func (c *client) checkCall(ctx context.Context, op string) error {
	if capable, ok := c.transport.(CapableTransport); !ok || !capable.SupportsPolicyDocuments() {
		return errors.NewUnimplemented(op, fmt.Sprintf("policy documents are not carried by transport %T", c.transport))
	}
	if ctx == nil {
		return errors.NewInvalidInput(op, "context is required")
	}
	return nil
}

func checkAddress(op, kind, name string) error {
	if kind == "" {
		return errors.NewInvalidInput(op, "kind is required")
	}
	if name == "" {
		return errors.NewInvalidInput(op, "name is required")
	}
	return nil
}

// Put signs the document with the tenant's policy key and stores it.
func (c *client) Put(ctx context.Context, req *PutRequest) (*Document, error) {
	const op = "policydocuments.Put"
	if err := c.checkCall(ctx, op); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errors.NewInvalidInput(op, "request is required")
	}
	if err := checkAddress(op, req.Kind, req.Name); err != nil {
		return nil, err
	}
	if len(req.Spec) == 0 {
		return nil, errors.NewInvalidInput(op, "spec is required")
	}
	if !json.Valid(req.Spec) {
		return nil, errors.NewInvalidInput(op, "spec must be JSON")
	}
	resp, err := c.transport.Request(ctx, ServiceName, "Put", req)
	return answer(op, resp, err)
}

// Get reads a stored document back, verified on the server.
func (c *client) Get(ctx context.Context, req *GetRequest) (*Document, error) {
	const op = "policydocuments.Get"
	if err := c.checkCall(ctx, op); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errors.NewInvalidInput(op, "request is required")
	}
	if err := checkAddress(op, req.Kind, req.Name); err != nil {
		return nil, err
	}
	resp, err := c.transport.Request(ctx, ServiceName, "Get", req)
	return answer(op, resp, err)
}

func answer(op string, resp interface{}, err error) (*Document, error) {
	if err != nil {
		return nil, err
	}
	out, ok := resp.(*Document)
	if !ok || out == nil {
		return nil, errors.NewInternal(op, "unexpected response type from server")
	}
	return out, nil
}
