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

package orchestration

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	mountpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
)

// TestMountPolicy_AdmitsTheMountsAWorkspaceSpawnBuilds: the mount policy
// recognises the credential tmpfs and the signing socket by their shape alone,
// so the mounts this package builds are the ones that have to pass it, with
// nothing allowlisted by the operator.
func TestMountPolicy_AdmitsTheMountsAWorkspaceSpawnBuilds(t *testing.T) {
	root := filepath.Join(shortSocketDir(t), "s")
	session := filepath.Join(root, "0123456789ab")
	if err := os.MkdirAll(session, 0o700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(session, WorkspaceSigningAgentSocketFile)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("bind the session socket: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	policy := &mountpolicy.MountPolicy{SocketsRoot: root}
	if err := policy.Authorize("tenant-a", MountFieldExtraMounts, []container.ContainerMount{WorkspaceCredentialMount()}); err != nil {
		t.Errorf("the credential tier was refused: %v", err)
	}

	req := &SpawnSessionRequest{Workspace: &SessionWorkspace{TenantID: "tenant-a", ProjectID: "p1", Key: "k"}}
	ApplyWorkspaceSpec(req, &WorkspaceSpecFiles{}, socket)
	if len(req.ExtraMounts) == 0 {
		t.Fatal("ApplyWorkspaceSpec built no mount to authorize")
	}
	if err := policy.Authorize("tenant-a", MountFieldExtraMounts, req.ExtraMounts); err != nil {
		t.Errorf("the mounts ApplyWorkspaceSpec builds were denied: %v", err)
	}
	policy.SocketsRoot = ""
	if err := policy.Authorize("tenant-a", MountFieldExtraMounts, req.ExtraMounts); err == nil {
		t.Error("the signing socket was admitted with no sockets root")
	}
}
