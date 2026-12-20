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
	"context"
	"crypto/tls"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	grpclib "google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

var errKeyArgCaptured = stderrors.New("request captured")

// newCapturingGRPCClient returns an object gRPC client whose every call is
// recorded in *sent and then failed, so no server is needed.
func newCapturingGRPCClient(t *testing.T, sent *[]proto.Message) *grpc.Client {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
	require.NoError(t, err)
	capture := func(_ context.Context, _ string, req, _ any, _ *grpclib.ClientConn, _ grpclib.UnaryInvoker, _ ...grpclib.CallOption) error {
		*sent = append(*sent, req.(proto.Message))
		return errKeyArgCaptured
	}
	client, err := grpc.NewClient("127.0.0.1:1",
		grpc.WithLogger(log),
		grpc.WithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS13}),
		grpc.WithTimeout(time.Second),
		grpc.WithRetry(0, 10*time.Millisecond),
		grpc.WithDialOptions(grpclib.WithUnaryInterceptor(capture)),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// The key a migrated verb prints (bucket/key) names the object in every
// other object verb too: each converts its key arguments to the catalog's
// namespace:path spelling as put, get, head, list and delete do.
func TestObjectCLI_EveryVerbTakesTheDisplayedKey(t *testing.T) {
	restore := saveAndRestoreObjectGlobals(t)
	defer restore()
	globalTimeout = 5 * time.Second

	var sent []proto.Message
	// Each verb closes its client, so each gets a fresh one.
	objectStorageClientFactory = func() (*grpc.Client, error) { return newCapturingGRPCClient(t, &sent), nil }

	const shown, canonical = "docs/2026/report.pdf", "docs:2026/report.pdf"
	verbs := []struct {
		name string
		run  func() error
		key  func(proto.Message) []string
	}{
		{"copy", func() error {
			return runObjectCopyCommand(newObjectCopyCommand(), []string{shown, "docs/2026/copy.pdf"})
		},
			func(m proto.Message) []string {
				r := m.(*pb.CopyObjectRequest)
				return []string{r.GetSourceKey(), r.GetDestKey()}
			}},
		{"archive", func() error { return runObjectArchiveCommand(newObjectArchiveCommand(), []string{shown}) },
			func(m proto.Message) []string { return []string{m.(*pb.ArchiveObjectRequest).GetKey()} }},
		{"restore", func() error { return runObjectRestoreCommand(newObjectRestoreCommand(), []string{shown}) },
			func(m proto.Message) []string { return []string{m.(*pb.RestoreObjectRequest).GetKey()} }},
		{"verify", func() error { return runObjectVerifyCommand(newObjectVerifyCommand(), []string{shown}) },
			func(m proto.Message) []string { return []string{m.(*pb.VerifyObjectRequest).GetKey()} }},
		{"replicate", func() error { return runObjectReplicateCommand(newObjectReplicateCommand(), []string{shown}) },
			func(m proto.Message) []string { return []string{m.(*pb.ReplicateObjectRequest).GetKey()} }},
		{"migrate", func() error { return runObjectMigrateCommand(newObjectMigrateCommand(), []string{shown}) },
			func(m proto.Message) []string { return []string{m.(*pb.MigrateObjectRequest).GetKey()} }},
		{"metadata get", func() error { return runObjectMetadataGetCommand(newObjectMetadataGetCommand(), []string{shown}) },
			func(m proto.Message) []string { return []string{m.(*pb.GetObjectPolicyRequest).GetKey()} }},
		{"metadata update", func() error {
			cmd := newObjectMetadataUpdateCommand()
			objectMetadata = `{}` // the flag's default reset it
			return runObjectMetadataUpdateCommand(cmd, []string{shown})
		},
			func(m proto.Message) []string { return []string{m.(*pb.SetObjectPolicyRequest).GetKey()} }},
	}
	for _, v := range verbs {
		t.Run(v.name, func(t *testing.T) {
			before := len(sent)
			err := v.run()
			require.Error(t, err)
			require.Len(t, sent, before+1, "%s sent no request: %v", v.name, err)
			keys := v.key(sent[before])
			assert.Equal(t, canonical, keys[0], "%s key", v.name)
			if v.name == "copy" {
				assert.Equal(t, "docs:2026/copy.pdf", keys[1], "copy destination key")
			}
		})
	}
}
