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

package main

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// dataCLIService is the embedded backend the data command tests run against.
// It records each request and answers with one entity.
type dataCLIService struct {
	*testutil.MockQuicBaaS
	queries []*service.QueryRequest
	lists   []*service.ListRequest
}

// Query records req and streams one match.
func (s *dataCLIService) Query(_ context.Context, req *service.QueryRequest, stream chan<- *service.QueryResponse) error {
	defer close(stream)
	s.queries = append(s.queries, req)
	stream <- &service.QueryResponse{Entities: []*service.Entity{{ID: 7, Data: []byte(`{"email":"a@example.com"}`)}}}
	return nil
}

// List records req and streams an empty page.
func (s *dataCLIService) List(_ context.Context, req *service.ListRequest, stream chan<- *service.ListResponse) error {
	defer close(stream)
	s.lists = append(s.lists, req)
	stream <- &service.ListResponse{}
	return nil
}

// restoreDataFlags puts the data commands' flag variables back to their
// defaults when the test ends: registering the flags assigns the defaults.
func restoreDataFlags(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { _ = newDataCommands() })
}

// withDataCLI points the data commands at an embedded client over a
// recording service.
func withDataCLI(t *testing.T) *dataCLIService {
	t.Helper()
	svc := &dataCLIService{MockQuicBaaS: testutil.NewMockQuicBaaS()}
	client, err := quicbaas.NewClient("embedded", quicbaas.WithEmbedded(svc))
	require.NoError(t, err)

	origFactory, origTimeout := sdkClientFactory, globalTimeout
	sdkClientFactory = func() (quicbaas.Client, error) { return client, nil }
	globalTimeout = 5 * time.Second
	t.Cleanup(func() { sdkClientFactory, globalTimeout = origFactory, origTimeout })
	restoreDataFlags(t)
	return svc
}

// runData runs one data command with its flags parsed as from a shell.
func runData(args ...string) error {
	cmd := newDataCommands()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	return cmd.Execute()
}

// A query without --limit is answered on the embedded transport, which
// refuses a limit.
func TestDataQuery_PlainQuerySendsNoLimit(t *testing.T) {
	svc := withDataCLI(t)

	require.NoError(t, runData("query", "user", "--index", "email", "--value", "a@example.com"))

	require.Len(t, svc.queries, 1)
	assert.Equal(t, "user", svc.queries[0].EntityType)
	assert.Equal(t, "email", svc.queries[0].IndexName)
	assert.Equal(t, []byte("a@example.com"), svc.queries[0].Value)
}

// A limit the user gives is sent, and the refusal is returned.
func TestDataQuery_GivenLimitIsSentAndRefusalShown(t *testing.T) {
	svc := withDataCLI(t)

	var err error
	shown := captureStderr(t, func() {
		err = runData("query", "user", "--index", "email", "--value", "a@example.com", "--limit", "50")
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Limit")
	assert.Contains(t, shown, "Limit")
	assert.Empty(t, svc.queries)
}

// The list flags and the group's --consistency reach the request.
func TestDataList_FlagsReachTheRequest(t *testing.T) {
	svc := withDataCLI(t)

	require.NoError(t, runData("list", "user"))
	require.NoError(t, runData("list", "user", "--limit", "5", "--cursor", "next", "--consistency", "eventual"))

	require.Len(t, svc.lists, 2)
	assert.Equal(t, uint64(100), svc.lists[0].PageSize)
	assert.Empty(t, svc.lists[0].PageToken)
	assert.Equal(t, service.ConsistencyLevelLinearizable, svc.lists[0].Consistency)
	assert.Equal(t, uint64(5), svc.lists[1].PageSize)
	assert.Equal(t, "next", svc.lists[1].PageToken)
	assert.Equal(t, service.ConsistencyLevelEventual, svc.lists[1].Consistency)
}
