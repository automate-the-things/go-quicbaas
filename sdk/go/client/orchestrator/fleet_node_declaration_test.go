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

package orchestrator

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

func TestFleetNodeDeclaration_VerbsReachTheTransport(t *testing.T) {
	ctx := context.Background()

	// sent is a transport that records the request it was handed.
	sent := func(method string, resp interface{}, got *interface{}) Client {
		tr := okTransport(t, method, resp)
		answer := tr.requestFn
		tr.requestFn = func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			*got = req
			return answer(ctx, service, method, req)
		}
		return NewClient(tr)
	}

	var got interface{}
	want := &FleetNodeDeclaration{ID: "d1", Name: "edge-1"}

	declare := &DeclareFleetNodeRequest{TenantID: "acme", Name: "edge-1", DNSNames: []string{"edge-1.example.com"}}
	node, err := sent("DeclareFleetNode", want, &got).DeclareFleetNode(ctx, declare)
	if err != nil || node != want || got != interface{}(declare) {
		t.Fatalf("Declare = %+v, %v; sent %+v", node, err, got)
	}

	get := &GetFleetNodeDeclarationRequest{TenantID: "acme", ID: "d1"}
	node, err = sent("GetFleetNodeDeclaration", want, &got).GetFleetNodeDeclaration(ctx, get)
	if err != nil || node != want || got != interface{}(get) {
		t.Fatalf("Get = %+v, %v; sent %+v", node, err, got)
	}

	wantList := &ListFleetNodeDeclarationsResponse{Declarations: []*FleetNodeDeclaration{want}}
	named := &ListFleetNodeDeclarationsRequest{TenantID: "acme", Name: "edge-1"}
	list, err := sent("ListFleetNodeDeclarations", wantList, &got).ListFleetNodeDeclarations(ctx, named)
	if err != nil || list != wantList || got != interface{}(named) {
		t.Fatalf("List by name = %+v, %v; sent %+v", list, err, got)
	}

	// A nil list request is an empty one.
	if _, err = sent("ListFleetNodeDeclarations", wantList, &got).ListFleetNodeDeclarations(ctx, nil); err != nil {
		t.Fatalf("List(nil): %v", err)
	}
	if empty, ok := got.(*ListFleetNodeDeclarationsRequest); !ok || empty == nil || *empty != (ListFleetNodeDeclarationsRequest{}) {
		t.Fatalf("List(nil) sent %#v, want an empty request", got)
	}

	wantDeleted := &DeleteFleetNodeDeclarationResponse{ID: "d1", Deleted: true}
	del := &DeleteFleetNodeDeclarationRequest{TenantID: "acme", ID: "d1"}
	deleted, err := sent("DeleteFleetNodeDeclaration", wantDeleted, &got).DeleteFleetNodeDeclaration(ctx, del)
	if err != nil || deleted != wantDeleted || got != interface{}(del) {
		t.Fatalf("Delete = %+v, %v; sent %+v", deleted, err, got)
	}
}

func TestFleetNodeDeclaration_RefusesBeforeTheTransport(t *testing.T) {
	ctx := context.Background()
	unreached := func() Client {
		return NewClient(&mockTransport{requestFn: func(_ context.Context, _, method string, _ interface{}) (interface{}, error) {
			t.Errorf("%s reached the transport", method)
			return nil, errTransport()
		}})
	}
	var nilCtx context.Context

	refused := map[string]func(c Client) error{
		"declare nil":     func(c Client) error { _, err := c.DeclareFleetNode(ctx, nil); return err },
		"declare no name": func(c Client) error { _, err := c.DeclareFleetNode(ctx, &DeclareFleetNodeRequest{}); return err },
		"get nil":         func(c Client) error { _, err := c.GetFleetNodeDeclaration(ctx, nil); return err },
		"get no id": func(c Client) error {
			_, err := c.GetFleetNodeDeclaration(ctx, &GetFleetNodeDeclarationRequest{})
			return err
		},
		"delete nil": func(c Client) error { _, err := c.DeleteFleetNodeDeclaration(ctx, nil); return err },
		"delete no id": func(c Client) error {
			_, err := c.DeleteFleetNodeDeclaration(ctx, &DeleteFleetNodeDeclarationRequest{})
			return err
		},
		"list without a ctx": func(c Client) error { _, err := c.ListFleetNodeDeclarations(nilCtx, nil); return err },
	}
	for name, call := range refused {
		if err := call(unreached()); !errors.IsInvalidInput(err) {
			t.Errorf("%s: err = %v, want invalid input", name, err)
		}
	}

	// Each verb hands back the transport's error, and refuses an answer of
	// another type.
	verbs := map[string]func(c Client) error{
		"DeclareFleetNode": func(c Client) error {
			_, err := c.DeclareFleetNode(ctx, &DeclareFleetNodeRequest{Name: "edge-1"})
			return err
		},
		"GetFleetNodeDeclaration": func(c Client) error {
			_, err := c.GetFleetNodeDeclaration(ctx, &GetFleetNodeDeclarationRequest{ID: "d1"})
			return err
		},
		"ListFleetNodeDeclarations": func(c Client) error { _, err := c.ListFleetNodeDeclarations(ctx, nil); return err },
		"DeleteFleetNodeDeclaration": func(c Client) error {
			_, err := c.DeleteFleetNodeDeclaration(ctx, &DeleteFleetNodeDeclarationRequest{ID: "d1"})
			return err
		},
	}
	for method, call := range verbs {
		if err := call(NewClient(failTransport())); err == nil || err.Error() != errTransport().Error() {
			t.Errorf("%s: err = %v, want the transport's %v", method, err, errTransport())
		}
		if err := call(NewClient(okTransport(t, method, "not a declaration"))); !errors.IsServerError(err) {
			t.Errorf("%s: err = %v for a wrong answer, want a server error", method, err)
		}
	}
}
