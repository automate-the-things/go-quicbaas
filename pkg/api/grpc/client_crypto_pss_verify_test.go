package grpc

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	stderrors "errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// pkcs1Server answers Sign with a PKCS#1 v1.5 signature, as a server that
// predates the padding field does, and GetPublicKey with the key.
type pkcs1Server struct {
	pb.UnimplementedCryptoServer
	pb.UnimplementedKeyManagementServer
	key *rsa.PrivateKey
}

func (s *pkcs1Server) Sign(_ context.Context, req *pb.SignRequest) (*pb.SignResponse, error) {
	sum := sha256.Sum256(req.Message)
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		return nil, err
	}
	return &pb.SignResponse{KeyId: req.KeyId, KeyVersion: 1, Signature: sig}, nil
}

func (s *pkcs1Server) GetPublicKey(_ context.Context, req *pb.GetPublicKeyRequest) (*pb.GetPublicKeyResponse, error) {
	der, err := x509.MarshalPKIXPublicKey(&s.key.PublicKey)
	if err != nil {
		return nil, err
	}
	return &pb.GetPublicKeyResponse{KeyId: req.KeyId, PublicKey: der, Version: 1}, nil
}

func TestClientKMSSign_PSSRefusesPKCS1v15Reply(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	lis := bufconn.Listen(cryptoBufSize)
	srv := grpc.NewServer()
	fake := &pkcs1Server{key: key}
	pb.RegisterCryptoServer(srv, fake)
	pb.RegisterKeyManagementServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()
	client := &Client{conn: conn, connected: true, opts: &clientOptions{
		timeout: 5 * time.Second, maxRetries: 1,
		retryBackoff: 10 * time.Millisecond, maxRetryBackoff: 100 * time.Millisecond,
	}}

	req := &service.SignRequest{KeyID: "k", Message: []byte("m"), HashAlgorithm: service.HashAlgSHA256}
	resp, err := client.KMSSign(context.Background(), req)
	require.NoError(t, err, "PKCS#1 v1.5 requests are unchanged")
	require.NotEmpty(t, resp.Signature)

	req.Padding = service.SignaturePaddingPSS
	resp, err = client.KMSSign(context.Background(), req)
	require.Error(t, err)
	require.Nil(t, resp)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "got %v", err)
	require.Equal(t, errors.ErrInternal, qbErr.Code, "got %v", err)
}

// pssDeniedKeyServer signs RSA-PSS and confirms the padding and the salt
// saltReply, but refuses the public key lookup.
type pssDeniedKeyServer struct {
	pb.UnimplementedCryptoServer
	pb.UnimplementedKeyManagementServer
	key       *rsa.PrivateKey
	saltReply int32
}

func (s *pssDeniedKeyServer) Sign(_ context.Context, req *pb.SignRequest) (*pb.SignResponse, error) {
	sum := sha256.Sum256(req.Message)
	sig, err := rsa.SignPSS(rand.Reader, s.key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	if err != nil {
		return nil, err
	}
	return &pb.SignResponse{KeyId: req.KeyId, KeyVersion: 1, Signature: sig,
		Padding: pb.SignaturePadding_SIGNATURE_PADDING_PSS, PssSaltLength: s.saltReply}, nil
}

func (s *pssDeniedKeyServer) GetPublicKey(context.Context, *pb.GetPublicKeyRequest) (*pb.GetPublicKeyResponse, error) {
	return nil, status.Error(codes.PermissionDenied, "denied")
}

// A confirmed PSS reply is returned to a sign-only principal: the client
// never looks up the public key (keys:get) after the signature is made. A
// reply confirming another salt is refused.
func TestClientKMSSign_PSSConfirmedNeedsNoPublicKeyLookup(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	lis := bufconn.Listen(cryptoBufSize)
	srv := grpc.NewServer()
	fake := &pssDeniedKeyServer{key: key}
	pb.RegisterCryptoServer(srv, fake)
	pb.RegisterKeyManagementServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()
	client := &Client{conn: conn, connected: true, opts: &clientOptions{
		timeout: 5 * time.Second, maxRetries: 1,
		retryBackoff: 10 * time.Millisecond, maxRetryBackoff: 100 * time.Millisecond,
	}}

	req := &service.SignRequest{KeyID: "k", Message: []byte("m"), HashAlgorithm: service.HashAlgSHA256,
		Padding: service.SignaturePaddingPSS}
	resp, err := client.KMSSign(context.Background(), req)
	require.NoError(t, err)
	require.NotEmpty(t, resp.Signature)
	require.Equal(t, service.SignaturePaddingPSS, resp.Padding)
	require.Equal(t, 0, resp.PSSSaltLength)

	fake.saltReply = 20
	resp, err = client.KMSSign(context.Background(), req)
	require.Error(t, err, "a reply confirming another salt is refused")
	require.Nil(t, resp)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "got %v", err)
	require.Equal(t, errors.ErrInternal, qbErr.Code, "got %v", err)
}
