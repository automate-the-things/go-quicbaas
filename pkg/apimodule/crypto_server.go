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

package apimodule

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
)

// errNodeHMACUnserved is what the node answers for GenerateHMAC and
// VerifyHMAC.
var errNodeHMACUnserved = status.Error(codes.Unimplemented,
	"HMAC is not served on the node: the crypto backend has no stable MAC key")

// nodeCryptoServer is the quicbaas.kms.v1.Crypto server the node mounts. It
// serves every method of the embedded *grpcapi.CryptoServer except
// GenerateHMAC and VerifyHMAC. The production crypto backend
// (pkg/crypto's MemoryCryptoManager) derives a fresh random key on every
// HMAC call (GenerateDataKey), so VerifyHMAC of a MAC it generated always
// returns false. Until that backend has a stable MAC key, the node answers
// both RPCs Unimplemented instead of newly exposing a MAC that cannot be
// verified.
//
// Sign, Verify, Rewrap, and GenerateDataKey and GenerateWrappedDataKey with
// a context are served by the embedded server: the crypto service reports
// the key version that signed and the versions a rewrap read and wrote, and
// binds a data key's context as AAD, so the wrapped key only unwraps with it.
//
// None of this applies to a Unix-socket peer (isUnixPeer). Crypto was served
// to Unix-socket peers by the plain grpcapi.CryptoServer before it was mounted
// for TCP peers, and the Unix SDK calls every one of these methods, so a
// Unix-socket peer is served each of them by the embedded server unchanged.
// The refusals above cover only the peers that reach Crypto over TCP gRPC.
type nodeCryptoServer struct {
	*grpcapi.CryptoServer
}

var _ pb.CryptoServer = nodeCryptoServer{}

// GenerateHMAC is served to Unix-socket peers as before; any other peer gets Unimplemented; see nodeCryptoServer.
func (s nodeCryptoServer) GenerateHMAC(ctx context.Context, req *pb.HMACRequest) (*pb.HMACResponse, error) {
	if isUnixPeer(ctx) {
		return s.CryptoServer.GenerateHMAC(ctx, req)
	}
	return nil, errNodeHMACUnserved
}

// VerifyHMAC is served to Unix-socket peers as before; any other peer gets Unimplemented; see nodeCryptoServer.
func (s nodeCryptoServer) VerifyHMAC(ctx context.Context, req *pb.VerifyHMACRequest) (*pb.VerifyHMACResponse, error) {
	if isUnixPeer(ctx) {
		return s.CryptoServer.VerifyHMAC(ctx, req)
	}
	return nil, errNodeHMACUnserved
}
