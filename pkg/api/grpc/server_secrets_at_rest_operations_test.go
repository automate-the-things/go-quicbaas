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

package grpc

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

const atRestSecretID = "app/db-password"

// atRestSecretsService answers as the secrets service of a node with no seal:
// every operation that reads or writes a value is refused, and the ones that
// list versions or remove a secret work. deletes records each removal.
type atRestSecretsService struct {
	*mockSecretsService
	deletes chan service.DeleteSecretRequest
}

func sealRefusal(op string) error {
	return &errors.QBError{Code: errors.ErrPreconditionFailed, Op: op, Err: secrets.ErrAtRestEncryptionRequired}
}

func (s *atRestSecretsService) EnsureSecret(context.Context, *service.EnsureSecretRequest) (*service.EnsureSecretResponse, error) {
	return nil, sealRefusal("Manager.EnsureSecretVersion")
}

func newAtRestSecretsService() *atRestSecretsService {
	mock := newUnsealedSecretsMock()
	mock.listSecretsFunc = func(context.Context, *service.ListSecretsRequest) (*service.ListSecretsResponse, error) {
		return nil, sealRefusal("Manager.List")
	}
	mock.getSecretVersionFunc = func(context.Context, *service.GetSecretVersionRequest) (*service.GetSecretVersionResponse, error) {
		return nil, sealRefusal("Manager.GetVersion")
	}
	mock.rollbackSecretFunc = func(context.Context, *service.RollbackSecretRequest) (*service.RollbackSecretResponse, error) {
		return nil, sealRefusal("Manager.Rollback")
	}
	mock.rotateSecretFunc = func(context.Context, *service.RotateSecretRequest) (*service.RotateSecretResponse, error) {
		return nil, sealRefusal("Manager.StoreVersionIfCurrent")
	}
	mock.setRotationPolicyFunc = func(context.Context, *service.SetRotationPolicyRequest) (*service.SetRotationPolicyResponse, error) {
		return nil, sealRefusal("Manager.Get")
	}
	mock.getRotationPolicyFunc = func(context.Context, *service.GetRotationPolicyRequest) (*service.GetRotationPolicyResponse, error) {
		return nil, sealRefusal("Manager.Get")
	}
	mock.updateSecretStatusFunc = func(context.Context, *service.UpdateSecretStatusRequest) (*service.UpdateSecretStatusResponse, error) {
		return nil, sealRefusal("Manager.Get")
	}
	mock.getSecretsByPrefixFunc = func(context.Context, *service.GetSecretsByPrefixRequest) (*service.GetSecretsByPrefixResponse, error) {
		return nil, sealRefusal("Manager.List")
	}
	mock.listSecretVersionsFunc = func(context.Context, *service.ListSecretVersionsRequest) (*service.ListSecretVersionsResponse, error) {
		return &service.ListSecretVersionsResponse{Versions: []*service.SecretVersion{{Version: 1}, {Version: 2}}}, nil
	}
	svc := &atRestSecretsService{mockSecretsService: mock, deletes: make(chan service.DeleteSecretRequest, 1)}
	mock.deleteSecretFunc = func(_ context.Context, req *service.DeleteSecretRequest) (*service.DeleteSecretResponse, error) {
		svc.deletes <- *req
		return &service.DeleteSecretResponse{Deleted: true}, nil
	}
	return svc
}

// dialAtRestSecrets serves svc on a real listener of the network and returns a
// client connected to it.
func dialAtRestSecrets(t *testing.T, network string, svc service.SecretsService) pb.SecretsManagementClient {
	t.Helper()
	address, scheme := "127.0.0.1:0", ""
	if network == "unix" {
		address, scheme = filepath.Join(t.TempDir(), "s"), "unix://"
	}
	listener, err := net.Listen(network, address)
	require.NoError(t, err)
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
	require.NoError(t, err)
	server := grpc.NewServer()
	pb.RegisterSecretsManagementServer(server, NewSecretsServer(svc, log))
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		assert.NoError(t, <-served)
	})
	conn, err := grpc.NewClient(scheme+listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	return pb.NewSecretsManagementClient(conn)
}

// TestSecretsServer_AtRestRefusesEveryValueOperation: over TCP and over the
// Unix socket, each operation that reads or writes a value answers
// FailedPrecondition and names the settings to change.
func TestSecretsServer_AtRestRefusesEveryValueOperation(t *testing.T) {
	operations := []struct {
		name string
		call func(ctx context.Context, c pb.SecretsManagementClient) error
	}{
		{"store", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.StoreSecret(ctx, &pb.StoreSecretRequest{Name: atRestSecretID, Data: []byte("v")})
			return err
		}},
		{"rotate", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.RotateSecret(ctx, &pb.RotateSecretRequest{SecretId: atRestSecretID, NewData: []byte("v")})
			return err
		}},
		{"roll back", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.RollbackSecret(ctx, &pb.RollbackSecretRequest{SecretId: atRestSecretID, TargetVersion: 1})
			return err
		}},
		{"ensure", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.EnsureSecret(ctx, &pb.EnsureSecretRequest{SecretId: atRestSecretID, Length: 8, Encoding: "hex"})
			return err
		}},
		{"get", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.GetSecret(ctx, &pb.GetSecretRequest{SecretId: atRestSecretID})
			return err
		}},
		{"get version", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.GetSecretVersion(ctx, &pb.GetSecretVersionRequest{SecretId: atRestSecretID, Version: 1})
			return err
		}},
		{"get by prefix", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.GetSecretsByPrefix(ctx, &pb.GetSecretsByPrefixRequest{Prefix: "app/", IncludeData: true})
			return err
		}},
		{"list", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.ListSecrets(ctx, &pb.ListSecretsRequest{})
			return err
		}},
		{"watch", func(ctx context.Context, c pb.SecretsManagementClient) error {
			stream, err := c.WatchSecretsByPrefix(ctx, &pb.WatchSecretsRequest{Prefix: "app/"})
			if err != nil {
				return err
			}
			_, err = stream.Recv()
			return err
		}},
		{"set rotation policy", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.SetRotationPolicy(ctx, &pb.SetRotationPolicyRequest{SecretId: atRestSecretID, Policy: &pb.SecretRotationPolicy{}})
			return err
		}},
		{"get rotation policy", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.GetRotationPolicy(ctx, &pb.GetRotationPolicyRequest{SecretId: atRestSecretID})
			return err
		}},
		{"update status", func(ctx context.Context, c pb.SecretsManagementClient) error {
			_, err := c.UpdateSecretStatus(ctx, &pb.UpdateSecretStatusRequest{SecretId: atRestSecretID, Status: pb.SecretStatus_SECRET_STATUS_DISABLED})
			return err
		}},
	}
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) {
			client := dialAtRestSecrets(t, network, newAtRestSecretsService())
			for _, op := range operations {
				t.Run(op.name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					err := op.call(ctx, client)
					require.Error(t, err)
					assert.Equal(t, codes.FailedPrecondition, status.Code(err))
					assert.Contains(t, status.Convert(err).Message(), "seal.enabled")
					assert.Contains(t, status.Convert(err).Message(), "seal.strategy")
				})
			}
		})
	}
}

// TestSecretsServer_AtRestCleanupWorks: listing versions, deleting and
// destroying answer over TCP and over the Unix socket on the same node.
func TestSecretsServer_AtRestCleanupWorks(t *testing.T) {
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) {
			svc := newAtRestSecretsService()
			client := dialAtRestSecrets(t, network, svc)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			versions, err := client.ListSecretVersions(ctx, &pb.ListSecretVersionsRequest{SecretId: atRestSecretID})
			require.NoError(t, err)
			assert.Len(t, versions.GetVersions(), 2)

			for _, destroy := range []bool{false, true} {
				resp, err := client.DeleteSecret(ctx, &pb.DeleteSecretRequest{SecretId: atRestSecretID, PermanentlyDelete: destroy})
				require.NoError(t, err)
				assert.True(t, resp.GetDeleted())
				assert.Equal(t, service.DeleteSecretRequest{SecretID: atRestSecretID, PermanentlyDelete: destroy}, <-svc.deletes)
			}
		})
	}
}
