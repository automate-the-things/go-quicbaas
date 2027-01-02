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

package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/fips140"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	xkmsssh "github.com/jeremyhahn/go-xkms/sdk/go/client/ssh"
)

// fakeGitSSHSigner resolves every key reference to one signer.
type fakeGitSSHSigner struct {
	signer ssh.Signer
}

func (f *fakeGitSSHSigner) Signer(context.Context, SSHKeyRef) (ssh.Signer, error) {
	return f.signer, nil
}

// newGitSSHTestSigner returns a signer over a new ed25519 key.
func newGitSSHTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey error: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("NewSignerFromKey error: %v", err)
	}
	return signer
}

// newGitSSHTestHostKeys returns an empty host-key pin store.
func newGitSSHTestHostKeys(t *testing.T) xkmsssh.HostKeyStore {
	t.Helper()
	backend, err := xkmsssh.NewFileStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStorage error: %v", err)
	}
	hostKeys, err := xkmsssh.NewHostKeyStore(backend)
	if err != nil {
		t.Fatalf("NewHostKeyStore error: %v", err)
	}
	return hostKeys
}

// gitSSHTestServer is an in-process SSH server that serves one repository
// with git upload-pack to the holder of one key.
type gitSSHTestServer struct {
	t        *testing.T
	listener net.Listener
	config   *ssh.ServerConfig
	repoDir  string
	wg       sync.WaitGroup
}

// newGitSSHTestServer starts a server for repoDir that accepts only the key
// allowed. It stops when the test ends.
// applyGitSSHTestFIPSAlgorithms limits the server's key exchanges, ciphers and
// MACs to FIPS-approved members when the process runs in FIPS 140-3 mode:
// x/crypto/ssh's defaults put X25519 first, which the Go Cryptographic Module
// refuses in FIPS 140-only mode. Outside FIPS mode the defaults stay.
func applyGitSSHTestFIPSAlgorithms(cfg *ssh.ServerConfig) {
	if !fips140.Enabled() {
		return
	}
	cfg.KeyExchanges = []string{ssh.KeyExchangeECDHP256, ssh.KeyExchangeECDHP384, ssh.KeyExchangeECDHP521}
	cfg.Ciphers = []string{ssh.CipherAES256CTR, ssh.CipherAES192CTR, ssh.CipherAES128CTR}
	cfg.MACs = []string{ssh.HMACSHA512ETM, ssh.HMACSHA256ETM, ssh.HMACSHA512, ssh.HMACSHA256}
}

func newGitSSHTestServer(t *testing.T, repoDir string, allowed ssh.PublicKey) *gitSSHTestServer {
	t.Helper()
	srv := &gitSSHTestServer{t: t, repoDir: repoDir}
	srv.config = &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), allowed.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("unknown key")
		},
	}
	applyGitSSHTestFIPSAlgorithms(srv.config)
	srv.config.AddHostKey(newGitSSHTestSigner(t))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv.listener = listener
	srv.wg.Add(1)
	go srv.serve()
	t.Cleanup(func() {
		_ = listener.Close()
		srv.wg.Wait()
	})
	return srv
}

func (s *gitSSHTestServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go s.handleConn(conn)
	}
}

func (s *gitSSHTestServer) handleConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() { _ = conn.Close() }()
	_, chans, reqs, err := ssh.NewServerConn(conn, s.config)
	if err != nil {
		// A connection the test's own cleanup closes is no fault; any other
		// failed handshake names its cause, such as a refused algorithm.
		if !errors.Is(err, net.ErrClosed) {
			s.t.Errorf("ssh handshake: %v", err)
		}
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ssh.DiscardRequests(reqs)
	}()
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "only session supported")
			continue
		}
		ch, chReqs, acceptErr := newCh.Accept()
		if acceptErr != nil {
			return
		}
		s.wg.Add(1)
		go s.handleSession(ch, chReqs)
	}
}

// handleSession answers the requests of one session channel. Only the first
// exec of git-upload-pack is served; every other request is refused.
func (s *gitSSHTestServer) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer s.wg.Done()
	served := false
	for req := range reqs {
		var payload struct{ Command string }
		ok := req.Type == "exec" && !served &&
			ssh.Unmarshal(req.Payload, &payload) == nil &&
			strings.HasPrefix(payload.Command, "git-upload-pack")
		if req.Type == "exec" && !ok {
			s.t.Errorf("unexpected exec request %q", payload.Command)
		}
		if req.WantReply {
			_ = req.Reply(ok, nil)
		}
		if ok {
			served = true
			s.wg.Add(1)
			go s.uploadPack(ch)
		}
	}
}

// uploadPack runs git upload-pack over the channel, reports its exit status
// and closes the channel. The received command text is never executed.
func (s *gitSSHTestServer) uploadPack(ch ssh.Channel) {
	defer s.wg.Done()
	defer func() { _ = ch.Close() }()

	cmd := exec.Command("git", "upload-pack", s.repoDir)
	cmd.Stdout = ch
	cmd.Stderr = ch.Stderr()
	// A pipe rather than cmd.Stdin = ch: Wait would otherwise wait for the
	// client to close its side, and the client waits for the exit status.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.t.Errorf("upload-pack stdin: %v", err)
		return
	}
	if err := cmd.Start(); err != nil {
		s.t.Errorf("start upload-pack: %v", err)
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_, _ = io.Copy(stdin, ch)
		_ = stdin.Close()
	}()

	var status struct{ Status uint32 }
	if err := cmd.Wait(); err != nil {
		s.t.Errorf("upload-pack: %v", err)
		status.Status = 1
	}
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(&status))
}

// TestGitProvisioner_SSHOffersTheStoredKey clones over a real SSH connection
// from a server that accepts only the stored key. It sets the environment, so
// it does not run in parallel.
func TestGitProvisioner_SSHOffersTheStoredKey(t *testing.T) {
	// The stock ssh client exits for a uid with no passwd entry, as CI's is;
	// this runs before TMPDIR is set below, so its files are not under it.
	stockSSHKeygenResolvesTheUid(t)
	repoURL, wantSHA, _ := initLocalGitRepo(t)
	workspace := t.TempDir()

	// The agent's socket is made under TMPDIR, and a socket path has a limit
	// of about 108 characters, so the directory name is short.
	tmpDir, err := os.MkdirTemp("", "g")
	if err != nil {
		t.Fatalf("MkdirTemp error: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")

	stored := newGitSSHTestSigner(t)
	srv := newGitSSHTestServer(t, strings.TrimPrefix(repoURL, "file://"), stored.PublicKey())

	hostKeys := newGitSSHTestHostKeys(t)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p := &GitProvisioner{SSHSigner: &fakeGitSSHSigner{signer: stored}, HostKeys: hostKeys}
	sha, err := p.Clone(ctx, &GitCloneRequest{
		RepoURL: "ssh://git@" + srv.listener.Addr().String() + "/repo.git",
		Dir:     workspace,
		GitCredentials: GitCredentials{
			TenantID: "tenant-1",
			SSHKey:   SSHKeyRef{Name: "deploy-key"},
		},
	})
	if err != nil {
		t.Fatalf("Clone error: %v", err)
	}
	if sha != wantSHA {
		t.Errorf("Clone SHA = %q, want %q", sha, wantSHA)
	}

	walkErr := filepath.WalkDir(tmpDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == "identity.pub" {
			t.Errorf("identity file left after the clone: %s", path)
		}
		return nil
	})
	if walkErr != nil {
		t.Errorf("WalkDir error: %v", walkErr)
	}
}

// TestGitProvisioner_SSHSetupFailure drives the two failures between the
// resolved key and the clone. It sets TMPDIR, so it does not run in parallel.
func TestGitProvisioner_SSHSetupFailure(t *testing.T) {
	tests := []struct {
		name       string
		tmpDir     func(t *testing.T) string
		wantReason string
	}{
		{
			name: "the public key file cannot be written",
			tmpDir: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "missing")
			},
			wantReason: "failed to write the ssh public key file",
		},
		{
			// The agent's socket path is over the limit of about 108 characters.
			name: "the agent session cannot start",
			tmpDir: func(t *testing.T) string {
				dir := filepath.Join(t.TempDir(), strings.Repeat("d", 120))
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatalf("Mkdir error: %v", err)
				}
				return dir
			},
			wantReason: "failed to start ssh agent session",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &GitProvisioner{
				SSHSigner: &fakeGitSSHSigner{signer: newGitSSHTestSigner(t)},
				HostKeys:  newGitSSHTestHostKeys(t),
			}
			workspace := t.TempDir()
			tmpDir := tt.tmpDir(t)
			t.Setenv("TMPDIR", tmpDir)

			_, err := p.Clone(context.Background(), &GitCloneRequest{
				RepoURL: "ssh://git@127.0.0.1:1/repo.git",
				Dir:     workspace,
				GitCredentials: GitCredentials{
					TenantID: "tenant-1",
					SSHKey:   SSHKeyRef{Name: "deploy-key"},
				},
			})
			var credErr *GitCredentialError
			if !errors.As(err, &credErr) {
				t.Fatalf("Clone error = %T %v, want GitCredentialError", err, err)
			}
			if credErr.Ref != "deploy-key" || credErr.Reason != tt.wantReason || credErr.Err == nil {
				t.Errorf("Clone error = %+v, want ref deploy-key, reason %q and a cause", credErr, tt.wantReason)
			}

			left, globErr := filepath.Glob(filepath.Join(tmpDir, "git-ssh-*"))
			if globErr != nil {
				t.Fatalf("Glob error: %v", globErr)
			}
			if len(left) != 0 {
				t.Errorf("identity directory left after the failure: %v", left)
			}
		})
	}
}
