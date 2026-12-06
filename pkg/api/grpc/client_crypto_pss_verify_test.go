package grpc

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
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

// verifyPSSSignature accepts an RSA-PSS signature and refuses a PKCS#1 v1.5
// signature over the same message, so the client never returns a non-PSS
// signature for a PSS request.
func TestVerifyPSSSignature(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	message := []byte("sign me with RSA-PSS")

	t.Run("SHA256 message", func(t *testing.T) {
		sum := sha256.Sum256(message)
		pss, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		require.NoError(t, err)
		require.NoError(t, verifyPSSSignature(der, message, false, service.HashAlgSHA256, 0, pss))
		require.NoError(t, verifyPSSSignature(der, message, false, "", 0, pss), "empty hash means SHA256")

		v15, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		require.NoError(t, err)
		require.Error(t, verifyPSSSignature(der, message, false, service.HashAlgSHA256, 0, v15))
	})

	t.Run("pre-hashed SHA512", func(t *testing.T) {
		sum := sha512.Sum512(message)
		pss, err := rsa.SignPSS(rand.Reader, key, crypto.SHA512, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		require.NoError(t, err)
		require.NoError(t, verifyPSSSignature(der, sum[:], true, service.HashAlgSHA512, 0, pss))

		v15, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA512, sum[:])
		require.NoError(t, err)
		require.Error(t, verifyPSSSignature(der, sum[:], true, service.HashAlgSHA512, 0, v15))
	})

	t.Run("enforces the requested salt length", func(t *testing.T) {
		sum := sha256.Sum256(message)
		salt32, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: 32})
		require.NoError(t, err)
		require.Error(t, verifyPSSSignature(der, message, false, service.HashAlgSHA256, 20, salt32), "wire salt 20")
		require.NoError(t, verifyPSSSignature(der, message, false, service.HashAlgSHA256, 32, salt32))
		require.NoError(t, verifyPSSSignature(der, message, false, service.HashAlgSHA256, service.PSSSaltLengthAuto, salt32))

		salt20, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: 20})
		require.NoError(t, err)
		require.Error(t, verifyPSSSignature(der, message, false, service.HashAlgSHA256, 0, salt20), "wire 0 is a salt equal to the hash")

		equalsHash, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		require.NoError(t, err)
		require.NoError(t, verifyPSSSignature(der, message, false, service.HashAlgSHA256, 0, equalsHash))
	})

	t.Run("refuses other inputs", func(t *testing.T) {
		sum := sha256.Sum256(message)
		pss, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		require.NoError(t, err)
		require.Error(t, verifyPSSSignature(der, message, false, "SHA3-256", 0, pss), "unsupported hash")
		require.Error(t, verifyPSSSignature([]byte("not a key"), message, false, service.HashAlgSHA256, 0, pss))
		require.Error(t, verifyPSSSignature(der, message, false, service.HashAlgSHA256, 0, nil))
	})
}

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

// pssDeniedKeyServer signs RSA-PSS but refuses the public key lookup.
type pssDeniedKeyServer struct {
	pb.UnimplementedCryptoServer
	pb.UnimplementedKeyManagementServer
	key *rsa.PrivateKey
}

func (s *pssDeniedKeyServer) Sign(_ context.Context, req *pb.SignRequest) (*pb.SignResponse, error) {
	sum := sha256.Sum256(req.Message)
	sig, err := rsa.SignPSS(rand.Reader, s.key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	if err != nil {
		return nil, err
	}
	return &pb.SignResponse{KeyId: req.KeyId, KeyVersion: 1, Signature: sig}, nil
}

func (s *pssDeniedKeyServer) GetPublicKey(context.Context, *pb.GetPublicKeyRequest) (*pb.GetPublicKeyResponse, error) {
	return nil, status.Error(codes.PermissionDenied, "denied")
}

func TestClientKMSSign_PSSPublicKeyLookupDeniedIsNotInternal(t *testing.T) {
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
	require.Error(t, err)
	require.Nil(t, resp)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "got %v", err)
	require.Equal(t, errors.ErrForbidden, qbErr.Code, "got %v", err)
	require.NotContains(t, err.Error(), "did not return an RSA-PSS signature")
}
