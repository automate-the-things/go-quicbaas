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

package deploy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func lifecycleLayout() Layout {
	return (&Spec{ProjectsRoot: "/srv/projects"}).Layout("/home/u")
}

// installAs makes the fixture look like a node deployed under supervisor.
func installAs(srv *testSSHServer, l Layout, supervisor Supervisor) {
	srv.setExec(fileExistsCommand(l.UnitFile), "", "", supervisor != SupervisorSystemd)
	srv.setExec(fileExistsCommand(l.StartScript), "", "", supervisor != SupervisorNohup)
}

func TestInstalledSupervisor(t *testing.T) {
	l := lifecycleLayout()
	for _, want := range []Supervisor{SupervisorSystemd, SupervisorNohup, SupervisorNone} {
		srv := newTestSSHServer(t, "u", "p")
		installAs(srv, l, want)
		if got := InstalledSupervisor(context.Background(), lingerTestClient(t, srv), l); got != want {
			t.Fatalf("InstalledSupervisor = %q, want %q", got, want)
		}
	}
}

func TestStopAgent(t *testing.T) {
	l := lifecycleLayout()

	srv := newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorSystemd)
	if got, err := StopNode(context.Background(), lingerTestClient(t, srv), l); err != nil || got != SupervisorSystemd {
		t.Fatalf("systemd stop: %q %v", got, err)
	}
	if !srv.executed("systemctl --user stop 'quicbaas-agent.service'") {
		t.Fatalf("unit not stopped: %v", srv.ranCommands())
	}

	srv = newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorNohup)
	if got, err := StopNode(context.Background(), lingerTestClient(t, srv), l); err != nil || got != SupervisorNohup {
		t.Fatalf("nohup stop: %q %v", got, err)
	}
	if !srv.executed(stopNohupCommand(l)) {
		t.Fatalf("nohup process not stopped: %v", srv.ranCommands())
	}

	srv = newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorNone)
	var notDeployed *NotDeployedError
	if _, err := StopNode(context.Background(), lingerTestClient(t, srv), l); !errors.As(err, &notDeployed) {
		t.Fatalf("stop on an empty node: want NotDeployedError, got %v", err)
	}

	srv = newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorSystemd)
	srv.setExec("systemctl --user stop 'quicbaas-agent.service'", "", "Failed to stop", true)
	var execErr *RemoteExecError
	if _, err := StopNode(context.Background(), lingerTestClient(t, srv), l); !errors.As(err, &execErr) {
		t.Fatalf("failed stop: want RemoteExecError, got %v", err)
	}
}

// TestStartAgent_SystemdEnsuresLinger: a start is a start over this SSH
// session, so the same linger rule as the install applies — without it the
// agent would die when `fleet start` disconnects.
func TestStartAgent_SystemdEnsuresLinger(t *testing.T) {
	l := lifecycleLayout()
	srv := newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorSystemd)
	srv.setExec("loginctl show-user 'u' -p Linger", "Linger=yes\n", "", false)
	if got, err := StartNode(context.Background(), lingerTestClient(t, srv), l); err != nil || got != SupervisorSystemd {
		t.Fatalf("start: %q %v", got, err)
	}
	ran := srv.ranCommands()
	linger := slices.Index(ran, "loginctl show-user 'u' -p Linger")
	start := slices.Index(ran, "systemctl --user start 'quicbaas-agent.service'")
	if linger < 0 || start < 0 || linger > start {
		t.Fatalf("linger must be checked before the unit starts: %v", ran)
	}

	srv = newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorSystemd)
	srv.setExec("loginctl show-user 'u' -p Linger", "Linger=no\n", "", false)
	srv.setExec("sudo -n loginctl enable-linger 'u'", "", "password required", true)
	var linger2 *LingerNotEnabledError
	if _, err := StartNode(context.Background(), lingerTestClient(t, srv), l); !errors.As(err, &linger2) {
		t.Fatalf("want LingerNotEnabledError, got %v", err)
	}
	if srv.executed("systemctl --user start 'quicbaas-agent.service'") {
		t.Fatal("unit started without lingering")
	}
}

func TestStartAgent_NohupAndNothing(t *testing.T) {
	l := lifecycleLayout()
	srv := newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorNohup)
	if got, err := StartNode(context.Background(), lingerTestClient(t, srv), l); err != nil || got != SupervisorNohup {
		t.Fatalf("nohup start: %q %v", got, err)
	}
	if !srv.executed("sh " + shellQuotePath(l.StartScript)) {
		t.Fatalf("start script not run: %v", srv.ranCommands())
	}

	srv = newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorNone)
	var notDeployed *NotDeployedError
	if _, err := StartNode(context.Background(), lingerTestClient(t, srv), l); !errors.As(err, &notDeployed) {
		t.Fatalf("want NotDeployedError, got %v", err)
	}
	if !strings.Contains(notDeployed.Error(), l.UnitFile) {
		t.Fatalf("error does not name what it looked for: %v", notDeployed)
	}
}

// TestUninstallAgent_KeepsWorkspaces: undeploy removes the install and the
// identity, disables the unit, and leaves the checkouts alone.
func TestUninstallAgent_KeepsWorkspaces(t *testing.T) {
	l := lifecycleLayout()
	srv := newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorSystemd)

	result, err := UninstallNode(context.Background(), lingerTestClient(t, srv), l, false)
	if err != nil {
		t.Fatalf("UninstallNode: %v", err)
	}
	ran := strings.Join(srv.ranCommands(), "\n")
	for _, want := range []string{
		"systemctl --user disable --now 'quicbaas-agent.service'",
		"rm -f '/home/u/.config/systemd/user/quicbaas-agent.service'",
		"systemctl --user daemon-reload",
		"'/home/u/.quicbaas/bin/quicbaas'",
		"'/home/u/.quicbaas/bin/agent.yaml'",
		"'/home/u/.quicbaas/agent/agent.key'",
		"rm -f '/home/u/.quicbaas/agent/work/credentials/fleet_credentials/1' '/home/u/.quicbaas/agent/work/credentials.json'",
	} {
		if !strings.Contains(ran, want) {
			t.Fatalf("undeploy did not run %q:\n%s", want, ran)
		}
	}
	if strings.Contains(ran, "rm -rf") || slices.Contains(result.Removed, l.ProjectsRoot) || slices.Contains(result.Removed, l.WorkDir) {
		t.Fatalf("workspaces removed without --purge-workspaces:\n%s", ran)
	}
	if result.Supervisor != SupervisorSystemd {
		t.Fatalf("supervisor = %q", result.Supervisor)
	}
}

func TestUninstallAgent_PurgeWorkspaces(t *testing.T) {
	l := lifecycleLayout()
	srv := newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorNohup)

	result, err := UninstallNode(context.Background(), lingerTestClient(t, srv), l, true)
	if err != nil {
		t.Fatalf("UninstallNode: %v", err)
	}
	if !srv.executed(stopNohupCommand(l)) {
		t.Fatal("nohup agent not stopped before removal")
	}
	if !srv.executed("rm -rf '/srv/projects' '/home/u/.quicbaas/agent/work'") {
		t.Fatalf("workspaces not purged: %v", srv.ranCommands())
	}
	if !slices.Contains(result.Removed, l.ProjectsRoot) {
		t.Fatalf("result does not list the purged projects root: %v", result.Removed)
	}
}

func TestUninstallAgent_AlreadyGoneSucceeds(t *testing.T) {
	l := lifecycleLayout()
	srv := newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorNone)
	result, err := UninstallNode(context.Background(), lingerTestClient(t, srv), l, false)
	if err != nil || result.Supervisor != SupervisorNone {
		t.Fatalf("undeploy of an empty node: %+v %v", result, err)
	}
}

func TestUninstallAgent_StopsOnFailure(t *testing.T) {
	l := lifecycleLayout()
	srv := newTestSSHServer(t, "u", "p")
	installAs(srv, l, SupervisorSystemd)
	srv.setExec("systemctl --user disable --now 'quicbaas-agent.service'", "", "boom", true)
	if _, err := UninstallNode(context.Background(), lingerTestClient(t, srv), l, false); err == nil {
		t.Fatal("a failed disable must fail the undeploy")
	}
	if srv.executed("rm -f '/home/u/.config/systemd/user/quicbaas-agent.service'") {
		t.Fatal("unit file removed although the unit could not be disabled")
	}
}

// fileTarget is a node whose files lie in a temporary directory. It carries
// out the removals an undeploy asks for, so a test sees what is left, and
// records every command.
type fileTarget struct {
	Target
	ran []string
}

func (f *fileTarget) Exec(_ context.Context, cmd string) (string, string, error) {
	f.ran = append(f.ran, cmd)
	verb, rest, _ := strings.Cut(cmd, " ")
	switch {
	case verb == "rm" && strings.HasPrefix(rest, "-rf "):
		return "", "", f.each(strings.TrimPrefix(rest, "-rf "), os.RemoveAll)
	case verb == "rm" && strings.HasPrefix(rest, "-f "):
		return "", "", f.each(strings.TrimPrefix(rest, "-f "), func(p string) error {
			info, err := os.Lstat(p)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err == nil && info.IsDir() {
				return &os.PathError{Op: "rm", Path: p, Err: errors.New("is a directory")}
			}
			return errors.Join(err, os.Remove(p))
		})
	case verb == "rmdir":
		// The command ends in "|| true": a directory that is not empty stays.
		_ = f.each(strings.TrimSuffix(rest, " 2>/dev/null || true"), func(p string) error {
			_ = syscall.Rmdir(p)
			return nil
		})
		return "", "", nil
	default:
		return "", "", errors.New("not on this node: " + cmd)
	}
}

// each calls fn for every path of a list of quoted words, each of which may
// end in a glob star.
func (f *fileTarget) each(words string, fn func(string) error) error {
	for _, word := range strings.Split(words, " ") {
		quoted, glob := strings.CutSuffix(word, "*")
		paths := []string{strings.Trim(quoted, "'")}
		if glob {
			var err error
			if paths, err = filepath.Glob(paths[0] + "*"); err != nil {
				return err
			}
		}
		for _, p := range paths {
			if err := fn(p); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeNodeFile(t *testing.T, name string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return name
}

func nodeFileExists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

// TestUninstallAgent_RemovesOnlyItsCredentials: a plain undeploy takes the
// credentials of this release and of the earlier one, and no other file.
func TestUninstallAgent_RemovesOnlyItsCredentials(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		l := (&Spec{}).Layout(t.TempDir())
		store := filepath.Join(l.WorkDir, "credentials")
		gone := []string{
			writeNodeFile(t, filepath.Join(store, "fleet_credentials", "1")),
			writeNodeFile(t, filepath.Join(store, "fleet_credentials", ".tmp-set-12")),
			writeNodeFile(t, filepath.Join(l.WorkDir, "credentials.json")),
			writeNodeFile(t, filepath.Join(l.WorkDir, "credentials.json.tmp-34")),
		}
		kept := []string{
			writeNodeFile(t, filepath.Join(l.WorkDir, "notes.json")),
			writeNodeFile(t, filepath.Join(l.ProjectsRoot, "job", "main.go")),
		}
		if foreign {
			kept = append(kept, writeNodeFile(t, filepath.Join(store, "notes.txt")))
		} else {
			gone = append(gone, store)
		}

		result, err := UninstallNode(context.Background(), &fileTarget{}, l, false)
		if err != nil {
			t.Fatalf("UninstallNode: %v", err)
		}
		for _, name := range gone {
			if nodeFileExists(name) {
				t.Errorf("%s is still on the node", name)
			}
		}
		for _, name := range kept {
			if !nodeFileExists(name) {
				t.Errorf("%s was removed", name)
			}
		}
		if !slices.Contains(result.Removed, gone[0]) || !slices.Contains(result.Removed, gone[2]) {
			t.Errorf("result does not list the credentials: %v", result.Removed)
		}
	}
}

// TestUninstallAgent_RefusesProjectsInCredentials: nothing is stopped or
// removed when the workspaces and the credentials share a directory.
func TestUninstallAgent_RefusesProjectsInCredentials(t *testing.T) {
	for name, projects := range map[string]string{
		"is the directory":    "work/credentials",
		"lies under it":       "work/credentials/projects",
		"lies in the records": "work/credentials/fleet_credentials/",
		"holds it":            "work",
	} {
		for _, purge := range []bool{false, true} {
			home := t.TempDir()
			dataDir := (&Spec{}).Layout(home).DataDir
			l := (&Spec{ProjectsRoot: dataDir + "/" + projects}).Layout(home)
			checkout := writeNodeFile(t, filepath.Join(l.ProjectsRoot, "job", "main.go"))

			node := &fileTarget{}
			_, err := UninstallNode(context.Background(), node, l, purge)
			if !nodeFileExists(checkout) {
				t.Errorf("%s, purge %t: the checkout was removed", name, purge)
			}
			var overlap *ProjectsRootOverlapError
			if !errors.As(err, &overlap) || !strings.Contains(overlap.Error(), "projects_root") {
				t.Errorf("%s, purge %t: want ProjectsRootOverlapError, got %v", name, purge, err)
			}
			if len(node.ran) != 0 {
				t.Errorf("%s, purge %t: ran %v", name, purge, node.ran)
			}
		}
	}
}

// TestEnrollmentRecordDir_IsTheStoresEntityType: the undeploy names the
// record from outside the daemon's package, so the two names must agree.
func TestEnrollmentRecordDir_IsTheStoresEntityType(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "credentials_store.go"))
	if err != nil {
		t.Fatalf("read the store's source: %v", err)
	}
	if !strings.Contains(string(source), `enrollmentEntityType = "`+enrollmentRecordDir+`"`) {
		t.Fatalf("the credential store no longer uses the entity type %q", enrollmentRecordDir)
	}
}

func TestReadAgentCertificate(t *testing.T) {
	l := lifecycleLayout()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "agent-agent-01"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))

	srv := newTestSSHServer(t, "u", "p")
	srv.setExec("cat "+shellQuotePath(l.CertFile), certPEM, "", false)
	cert, err := ReadNodeCertificate(context.Background(), lingerTestClient(t, srv), l)
	if err != nil || cert.Subject.CommonName != "agent-agent-01" {
		t.Fatalf("ReadNodeCertificate: %v %v", cert, err)
	}

	var missing *AgentIdentityMissingError
	for name, setup := range map[string]func(*testSSHServer){
		"absent":  func(s *testSSHServer) { s.setExec("cat "+shellQuotePath(l.CertFile), "", "No such file", true) },
		"not pem": func(s *testSSHServer) { s.setExec("cat "+shellQuotePath(l.CertFile), "junk", "", false) },
		"bad cert": func(s *testSSHServer) {
			s.setExec("cat "+shellQuotePath(l.CertFile), "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", "", false)
		},
	} {
		srv := newTestSSHServer(t, "u", "p")
		setup(srv)
		if _, err := ReadNodeCertificate(context.Background(), lingerTestClient(t, srv), l); !errors.As(err, &missing) {
			t.Fatalf("%s: want AgentIdentityMissingError, got %v", name, err)
		}
	}
}

func TestDialTCP_ClosedClient(t *testing.T) {
	var c *SSHClient
	var dialErr *SSHDialError
	if _, err := c.DialTCP(context.Background(), "x:1"); !errors.As(err, &dialErr) {
		t.Fatalf("want SSHDialError, got %v", err)
	}
}

// TestUninstallAgent_PurgeRefusesDangerousRoots: a projects_root typo must
// not become `rm -rf` of the root or the home directory.
func TestUninstallAgent_PurgeRefusesDangerousRoots(t *testing.T) {
	for _, root := range []string{"/", "/home/u", "/home", "/home/u/"} {
		l := (&Spec{ProjectsRoot: root}).Layout("/home/u")
		srv := newTestSSHServer(t, "u", "p")
		installAs(srv, l, SupervisorNone)
		var refused *PurgeRefusedError
		if _, err := UninstallNode(context.Background(), lingerTestClient(t, srv), l, true); !errors.As(err, &refused) {
			t.Fatalf("projects_root %q: want PurgeRefusedError, got %v", root, err)
		}
		for _, cmd := range srv.ranCommands() {
			if strings.HasPrefix(cmd, "rm ") {
				t.Fatalf("projects_root %q: ran %q", root, cmd)
			}
		}
	}
	if err := checkPurgeTarget("relative/dir", "/home/u"); err == nil {
		t.Fatal("relative purge target accepted")
	}
	if err := checkPurgeTarget("/home/u/.quicbaas/agent/work", "/home/u"); err != nil {
		t.Fatalf("work dir refused: %v", err)
	}
}
