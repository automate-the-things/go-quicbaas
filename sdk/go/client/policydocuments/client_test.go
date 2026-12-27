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

package policydocuments

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// fakeTransport records the last request and answers with resp.
type fakeTransport struct {
	transport.Transport
	capable         bool
	service, method string
	req             interface{}
	resp            interface{}
}

func (f *fakeTransport) SupportsPolicyDocuments() bool { return f.capable }

func (f *fakeTransport) Request(_ context.Context, service, method string, req interface{}) (interface{}, error) {
	f.service, f.method, f.req = service, method, req
	return f.resp, nil
}

func TestNewClient_NilTransport(t *testing.T) {
	assert.Nil(t, NewClient(nil))
}

func TestClient_PutAndGetSendTheVerb(t *testing.T) {
	ft := &fakeTransport{capable: true, resp: &Document{Kind: "admission", Name: "d", Version: 1}}
	c := NewClient(ft)
	put := &PutRequest{Kind: "admission", Name: "d", Version: 1, Spec: json.RawMessage(`{}`)}
	doc, err := c.Put(context.Background(), put)
	require.NoError(t, err)
	assert.Equal(t, ServiceName, ft.service)
	assert.Equal(t, "Put", ft.method)
	assert.Same(t, put, ft.req)
	assert.Equal(t, uint64(1), doc.Version)

	_, err = c.Get(context.Background(), &GetRequest{Kind: "admission", Name: "d"})
	require.NoError(t, err)
	assert.Equal(t, "Get", ft.method)
}

func TestClient_RefusesBadRequestsBeforeSending(t *testing.T) {
	ft := &fakeTransport{capable: true, resp: &Document{}}
	c := NewClient(ft)
	ctx := context.Background()
	for name, req := range map[string]*PutRequest{
		"nil":      nil,
		"no kind":  {Name: "d", Spec: json.RawMessage(`{}`)},
		"no name":  {Kind: "admission", Spec: json.RawMessage(`{}`)},
		"no spec":  {Kind: "admission", Name: "d"},
		"not json": {Kind: "admission", Name: "d", Spec: json.RawMessage(`{`)},
	} {
		_, err := c.Put(ctx, req)
		assert.Errorf(t, err, "put %s", name)
	}
	_, err := c.Get(ctx, &GetRequest{Kind: "admission"})
	assert.Error(t, err)
	_, err = c.Get(ctx, nil)
	assert.Error(t, err)
	var nilCtx context.Context // a nil context is the case under test
	_, err = c.Get(nilCtx, &GetRequest{Kind: "admission", Name: "d"})
	assert.Error(t, err)
	assert.Empty(t, ft.method, "nothing reached the transport")
}

func TestClient_RefusesATransportWithoutTheService(t *testing.T) {
	ft := &fakeTransport{capable: false, resp: &Document{}}
	_, err := NewClient(ft).Get(context.Background(), &GetRequest{Kind: "admission", Name: "d"})
	require.Error(t, err)
	assert.Empty(t, ft.method)
}

func TestClient_RefusesAnUnexpectedResponse(t *testing.T) {
	ft := &fakeTransport{capable: true, resp: "nope"}
	_, err := NewClient(ft).Get(context.Background(), &GetRequest{Kind: "admission", Name: "d"})
	require.Error(t, err)
}
