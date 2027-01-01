// Copyright (c) 2027 Jeremy Hahn
// Copyright (c) 2027 Automate The Things, LLC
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

//go:build integration

package arm64noderoles

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

func TestPiNodeRoles(t *testing.T) {
	// go-trusted-platform#2614's Raspberry Pi 4 templates give all three
	// roles the same QuicBaaS profile: embedded, file storage, no Raft.
	for _, role := range []string{"control-plane", "compute", "gateway"} {
		t.Run(role, func(t *testing.T) {
			if err := startPiNode(t, t.TempDir()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func startPiNode(t *testing.T, dir string) error {
	t.Helper()
	cfg := config.EmbeddedConfig()
	cfg.Server.Mode = config.ServerModeStandalone
	cfg.Storage.Backend = config.StorageBackendFile
	cfg.Storage.DataDir = dir
	cfg.Storage.WALDir = filepath.Join(dir, "wal")
	cfg.Storage.CacheSize = 64 << 20
	cfg.Raft.NodeID = 1
	cfg.Raft.RequestTimeout = 30 * time.Second
	cfg.IAM.SPIFFETrustDomain = "example.internal"
	cfg.Logging.Level = "warn"

	srv, err := server.NewServer(cfg)
	if err != nil {
		return fmt.Errorf("construct embedded node: %w", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Errorf("shut down embedded node: %v", err)
		}
	})
	if err := srv.Start(); err != nil {
		return fmt.Errorf("start embedded node: %w", err)
	}

	svc := srv.Service()
	if !srv.IsStarted() || svc == nil || srv.GetQRDBNodeClient() == nil {
		return errors.New("embedded node did not expose its service and datastore after startup")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	return checkReadiness(ctx, svc.Readiness)
}

func TestPiNodeRejectsBlockedDataDirectory(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatalf("create file to block the data directory: %v", err)
	}

	err := startPiNode(t, filepath.Join(blocked, "data"))
	if !errors.Is(err, syscall.ENOTDIR) {
		t.Fatalf("start node with a blocked data directory: got %v, want ENOTDIR", err)
	}
}

func checkReadiness(ctx context.Context, probe func(context.Context, *service.ReadinessRequest) (*service.ReadinessResponse, error)) error {
	result, err := probe(ctx, &service.ReadinessRequest{})
	if err != nil {
		return fmt.Errorf("check embedded node readiness: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("check embedded node readiness: %w", err)
	}
	if result == nil {
		return errors.New("embedded node readiness returned no result")
	}
	if !result.Ready {
		return fmt.Errorf("embedded node is not ready: %s", result.Reason)
	}
	return nil
}

func TestCheckReadinessRejectsUnreadyNodes(t *testing.T) {
	probeErr := errors.New("probe failed")
	for _, tc := range []struct {
		name     string
		result   *service.ReadinessResponse
		probeErr error
		cancel   bool
		want     string
		cause    error
	}{
		{name: "not ready", result: &service.ReadinessResponse{Reason: "starting"}, want: "embedded node is not ready: starting"},
		{name: "no result", want: "embedded node readiness returned no result"},
		{name: "probe failure", probeErr: probeErr, want: "check embedded node readiness", cause: probeErr},
		{name: "canceled probe", result: &service.ReadinessResponse{Ready: true}, cancel: true, want: "check embedded node readiness", cause: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			err := checkReadiness(ctx, func(context.Context, *service.ReadinessRequest) (*service.ReadinessResponse, error) {
				return tc.result, tc.probeErr
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkReadiness returned %v, want error containing %q", err, tc.want)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("readiness error %v does not wrap %v", err, tc.cause)
			}
		})
	}
}
