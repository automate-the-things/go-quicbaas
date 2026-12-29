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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	mountpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// =============================================================================
// The workspace spec — what the daemon hands a worker container
// =============================================================================
//
// THE DAEMON DOES NO CLONE, COPY OR WORKTREE. It hands the container a
// description of the checkout it should make and the credentials to make it
// with, and the clone happens INSIDE the container: the project and every
// context repository fresh, side by side, on the branch the strategy planned.
// A daemon that cloned would own a filesystem that has to be reaped, kept in
// step with the record, and reasoned about after a crash; a container that
// clones owns nothing that outlives it.
//
// HOW THE CREDENTIALS TRAVEL is the same way a pooled provider account's
// credential already travels (account_materialize.go): written into a FRESH
// per-spawn directory the daemon owns, bind-mounted read-only into the
// container. Never a value in argv, where every process on the host can read
// it, and never a value in the environment, where every child of the agent
// inherits it. The signing key never travels at all — what the container gets
// is a socket to an agent that holds it, so a compromised worker can ask for
// signatures while its container lives and hold nothing afterwards.

// WorkspaceSpecDir is where the spec directory is mounted in the container.
const WorkspaceSpecDir = "/run/quicbaas/workspace"

// WorkspaceSpecFile is the spec file's name inside WorkspaceSpecDir.
const WorkspaceSpecFile = "workspace.json"

// WorkspaceCredentialDir is the container's credential tier: a tmpfs of its
// own, mounted on every spawn that holds a forge credential (go-quicbaas#899).
//
// SECRET MATERIAL NEVER TOUCHES A DISK. The spec directory is written to the
// executing host's projects root and bind-mounted; a token beside it would sit
// on that host's persistent storage for the life of the session, and on it for
// good when a crash skipped the release. A tmpfs has no host source: it lives
// in the container's memory cgroup and is gone when the container is.
const WorkspaceCredentialDir = "/run/quicbaas/credentials" //nolint:gosec // G101: a mount path, not a credential

// WorkspaceForgeCredentialFile is the forge token's path in the container, on
// WorkspaceCredentialDir. The runner writes it through an exec once the
// container exists, the token on the exec's stdin, and git's credential
// helper reads it at the moment git asks.
const WorkspaceForgeCredentialFile = WorkspaceCredentialDir + "/forge-token"

// WorkspaceCredentialTmpfsBytes bounds the credential tier. It holds one
// token, so a page would do; a megabyte leaves room without letting the tier
// spend the container's memory budget.
const WorkspaceCredentialTmpfsBytes int64 = 1 << 20

// WorkspaceAllowedSignersFile is the allowed_signers file's name inside
// WorkspaceSpecDir. Present only when the attempt signs its commits, and
// holding exactly one entry: the public half of the key the signing agent
// serves. git reads it (gpg.ssh.allowedSignersFile) to decide whether a commit
// was signed by that key, which is how a commit the WORKER made is checked
// before anything publishes it.
const WorkspaceAllowedSignersFile = "allowed_signers"

// WorkspaceSpecEnv names the environment variable carrying the spec file's
// PATH — the path, never the contents.
const WorkspaceSpecEnv = "QUICBAAS_WORKSPACE_SPEC"

// WorkspaceKnownHostsFile is the known_hosts file's name inside
// WorkspaceSpecDir. Present only when the checkout is made over ssh, and
// holding exactly one entry: the forge host the project is cloned from,
// pinned to the public key the binding carries.
const WorkspaceKnownHostsFile = "known_hosts"

// WorkspaceSSHCommandEnv names the environment variable git reads the ssh
// invocation from. The daemon sets it so the worker's git verifies the forge
// against the mounted known_hosts and nothing else.
const WorkspaceSSHCommandEnv = "GIT_SSH_COMMAND"

// WorkspaceSigningAgentSocket is where the ephemeral, KMS-backed SSH signing
// agent's socket is mounted in the container. The worker's git reaches it
// through SSH_AUTH_SOCK; the key itself never enters the container.
const WorkspaceSigningAgentSocket = "/run/quicbaas/ssh-agent.sock"

// WorkspaceSigningAgentSocketFile is the socket's file name inside the
// per-session directory the daemon binds it in. It is fixed by the go-xkms
// SDK, which is why the mount policy can recognise a signing socket by its
// shape without being told about any one session.
const WorkspaceSigningAgentSocketFile = mountpolicy.SigningAgentSocketFile

// WorkspaceSigningAgentEnv names the environment variable git and ssh read
// the signing agent's socket path from.
const WorkspaceSigningAgentEnv = "SSH_AUTH_SOCK"

// WorkspaceCheckoutRoot is the directory the container clones into: the
// project at <root>/<project name>, each context repository at <root>/<name>.
const WorkspaceCheckoutRoot = "/workspace"

// workspaceSpecDirName is the name every spec directory begins with: one
// spawn's workspace spec and forge token, beside the session's workspace.
const workspaceSpecDirName = "quicbaas-workspace-"

// workspaceSpecDirMode is the mode of the directory the daemon writes; the
// container sees it read-only through the mount.
const workspaceSpecDirMode os.FileMode = 0o700

// workspaceSpecFileMode is the mode of every file in it. Read-only to its
// owner: nothing on the daemon side ever rewrites one of these files, and the
// container gets its copy through a read-only mount.
const workspaceSpecFileMode os.FileMode = 0o400

// WorkspaceRepoSpec names one repository the container clones.
type WorkspaceRepoSpec struct {
	// Name is the directory under WorkspaceCheckoutRoot the repository is
	// cloned into.
	Name string `json:"name"`

	// RepoURL is the remote.
	RepoURL string `json:"repo_url"`

	// Ref is the branch, tag or commit to check out.
	Ref string `json:"ref"`
}

// WorkspaceBranchPlan is the branch the container works on.
type WorkspaceBranchPlan struct {
	// Name is the branch the container checks out and the worker commits to.
	Name string `json:"name"`

	// Base is the ref the branch is created from when Create is set.
	Base string `json:"base,omitempty"`

	// Create says the branch does not exist on the remote yet. When it is
	// false the container fetches the branch a prior attempt pushed and
	// continues it.
	Create bool `json:"create,omitempty"`

	// Commit PINS the checkout to one commit: the container puts Name on
	// exactly this object rather than on wherever the remote branch happens
	// to point when it fetches.
	//
	// IT EXISTS BECAUSE A BRANCH MOVES AND A REVIEW MUST NOT. A caller that
	// read a head from the forge and then described the checkout by branch
	// name alone gets whatever the author pushed in between, and everything
	// it goes on to say — a verdict, a commit status — is then about a tree
	// nothing read. Naming the commit makes the two the same object or makes
	// the checkout fail, and there is no third outcome.
	//
	// Empty leaves the checkout on the remote branch, which is what a worker
	// continuing its own branch wants. It is mutually exclusive with Create:
	// a branch that does not exist yet has no commit to be pinned to.
	Commit string `json:"commit,omitempty"`
}

// WorkspaceSpec is the whole of what a worker container is told about the
// checkout it must make. It carries no credential values — the forge token
// is a sibling file and the signing key is behind a socket.
type WorkspaceSpec struct {
	// Project is the repository the work is about.
	Project WorkspaceRepoSpec `json:"project"`

	// ContextRepos are cloned beside the project, in this order.
	ContextRepos []WorkspaceRepoSpec `json:"context_repos,omitempty"`

	// Branch is the branch plan the strategy produced.
	Branch WorkspaceBranchPlan `json:"branch"`

	// CheckoutRoot is where the clones go; WorkspaceCheckoutRoot unless the
	// caller says otherwise.
	CheckoutRoot string `json:"checkout_root"`

	// ForgeTokenFile is the forge token's path in the container, on the
	// credential tier (WorkspaceForgeCredentialFile). Empty when the spawn
	// holds no token. The token is never in the spec directory.
	ForgeTokenFile string `json:"forge_token_file,omitempty"`

	// SSHHostKey is the forge's pinned host public key, one OpenSSH
	// public-key line. It is PUBLIC data — it is in the spec so the
	// container can see which key its clone was made to trust — and it is
	// required when Project.RepoURL is an ssh URL.
	SSHHostKey string `json:"ssh_host_key,omitempty"`

	// KnownHostsFile names the file holding the known_hosts written from
	// SSHHostKey, relative to the spec file's own directory. Empty when the
	// checkout needs no ssh.
	KnownHostsFile string `json:"known_hosts_file,omitempty"`

	// SigningKey is the public half of the key the attempt's signing agent
	// serves, one OpenSSH public-key line. It is PUBLIC data. The checkout
	// configures the worker's git to sign with it, and it is the one key the
	// allowed_signers file admits. Empty when the attempt signs nothing.
	SigningKey string `json:"signing_key,omitempty"`

	// RetiredSigningKeys is the project's trusted signing history
	// (CommitSigning.Retired). The allowed_signers file admits each one only
	// for commits made before it was retired, so a branch that already
	// carries a commit a retired key signed is verified rather than
	// orphaned by the rotation. PUBLIC data, like SigningKey.
	RetiredSigningKeys []RetiredSigningKey `json:"retired_signing_keys,omitempty"`

	// AllowedSignersFile names the file holding the allowed_signers written
	// from SigningKey, relative to the spec file's own directory. Empty when
	// the attempt signs nothing.
	AllowedSignersFile string `json:"allowed_signers_file,omitempty"`
}

// NewWorkspaceSpec builds the spec for one attempt at a project, taking the
// project's repository and context repositories and the planned branch.
func NewWorkspaceSpec(project *Project, branch WorkspaceBranchPlan) (WorkspaceSpec, error) {
	if project == nil {
		return WorkspaceSpec{}, &WorkspaceSpecInvalidError{Field: "project", Message: "a workspace belongs to a project"}
	}
	if project.Git.RepoURL == "" {
		return WorkspaceSpec{}, &WorkspaceSpecInvalidError{Field: "project.git.repo_url", Message: "the project names no repository"}
	}
	if branch.Name == "" {
		return WorkspaceSpec{}, &WorkspaceSpecInvalidError{Field: "branch.name", Message: "the container checks out a named branch"}
	}
	if branch.Create && branch.Base == "" {
		return WorkspaceSpec{}, &WorkspaceSpecInvalidError{Field: "branch.base", Message: "a new branch needs the ref it starts from"}
	}
	if branch.Create && branch.Commit != "" {
		return WorkspaceSpec{}, &WorkspaceSpecInvalidError{
			Field:   "branch.commit",
			Message: "a branch the remote does not have yet cannot be pinned to a commit on it",
		}
	}
	if err := ValidateContextRepos(project.ContextRepos); err != nil {
		return WorkspaceSpec{}, err
	}
	name := project.Name
	if err := (ContextRepo{Name: name, RepoURL: project.Git.RepoURL, Ref: branch.Name}).Validate(); err != nil {
		return WorkspaceSpec{}, &WorkspaceSpecInvalidError{
			Field:   "project.name",
			Message: "is the directory the project is cloned into and must be one path segment: " + name,
		}
	}
	spec := WorkspaceSpec{
		Project: WorkspaceRepoSpec{
			Name:    name,
			RepoURL: project.Git.RepoURL,
			Ref:     project.Git.DefaultBranch,
		},
		Branch:       branch,
		CheckoutRoot: WorkspaceCheckoutRoot,
	}
	for _, repo := range project.ContextRepos {
		if repo.Name == name {
			return WorkspaceSpec{}, &WorkspaceSpecInvalidError{
				Field:   "context_repos",
				Message: "context repository " + repo.Name + " would occupy the project's own directory",
			}
		}
		spec.ContextRepos = append(spec.ContextRepos, WorkspaceRepoSpec(repo))
	}
	return spec, nil
}

// WorkspaceSpecFiles is one spawn's workspace spec, ready to be written: the
// spec exactly as the container will read it, and the bytes of every file its
// directory holds.
//
// THE SPEC IS DECIDED HERE, ON THE DAEMON, AND WRITTEN WHEREVER THE SESSION
// RUNS. Deciding it — which sibling files exist, and therefore which paths the
// container's environment names — needs the binding and the forge token, which
// only the daemon holds. Writing it needs the host that mounts it, which is
// the executing host (session_workspace.go). So the two halves are separate,
// and what crosses between them is this value.
//
// THE SPEC COMES BACK because deciding it DECIDES things. A caller that kept
// its own copy would be applying a spec no container ever sees.
type WorkspaceSpecFiles struct {
	// Spec is what is written, with its file-naming fields filled in.
	Spec WorkspaceSpec

	// Files is the directory's content by file name: the spec itself, and
	// known_hosts and allowed_signers when the spec names them. Never a
	// credential: see WorkspaceCredentialDir.
	Files map[string][]byte
}

// Wipe zeroes every file's bytes and drops them, so nothing held for a spawn
// outlives the moment it was written or sent. It is safe on a
// nil receiver and idempotent.
func (f *WorkspaceSpecFiles) Wipe() {
	if f == nil {
		return
	}
	for name, content := range f.Files {
		for i := range content {
			content[i] = 0
		}
		delete(f.Files, name)
	}
}

// NewWorkspaceSpecFiles decides the spec directory for spec: which sibling
// files it holds, and their bytes. forgeCredential says whether the spawn
// holds a forge token, which the spec then names on the credential tier; the
// token itself is not among the files (go-quicbaas#899).
//
// AN SSH CHECKOUT IS REFUSED WITHOUT A PINNED HOST KEY, here, before any
// container is started. There is no accept-new and no learned key: a spec
// whose project is cloned over ssh and whose binding pinned nothing names a
// forge nothing can vouch for, and the error says which binding field the
// operator has to fill in.
func NewWorkspaceSpecFiles(spec WorkspaceSpec, forgeCredential bool) (*WorkspaceSpecFiles, error) {
	if forgeCredential {
		spec.ForgeTokenFile = WorkspaceForgeCredentialFile
	} else {
		spec.ForgeTokenFile = ""
	}
	knownHosts, hostKeyErr := KnownHostsFor(spec.Project.RepoURL, spec.SSHHostKey)
	if hostKeyErr != nil {
		return nil, hostKeyErr
	}
	if knownHosts != "" {
		spec.KnownHostsFile = WorkspaceKnownHostsFile
	} else {
		spec.KnownHostsFile = ""
	}
	allowedSigners := AllowedSignersFor(spec.SigningKey, spec.RetiredSigningKeys)
	if allowedSigners != "" {
		spec.AllowedSignersFile = WorkspaceAllowedSignersFile
	} else {
		spec.AllowedSignersFile = ""
	}
	encoded, marshalErr := json.MarshalIndent(spec, "", "  ")
	if marshalErr != nil {
		return nil, &WorkspaceSpecInvalidError{Field: "spec", Message: "does not encode: " + marshalErr.Error()}
	}
	files := map[string][]byte{WorkspaceSpecFile: encoded}
	if knownHosts != "" {
		files[WorkspaceKnownHostsFile] = []byte(knownHosts)
	}
	if allowedSigners != "" {
		files[WorkspaceAllowedSignersFile] = []byte(allowedSigners)
	}
	return &WorkspaceSpecFiles{Spec: spec, Files: files}, nil
}

// writeWorkspaceSpecDir writes files into a fresh directory under parent and
// returns it with the cleanup that removes it. See writeSpecDirIn.
func writeWorkspaceSpecDir(parent string, files map[string][]byte) (string, func(), error) {
	root, err := os.OpenRoot(parent)
	if err != nil {
		return "", nil, &WorkspaceSpecMaterializeError{Message: "opening the spec directory's parent failed", Cause: err}
	}
	defer root.Close()
	name, err := writeSpecDirIn(root, ".", files)
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		if r, openErr := os.OpenRoot(parent); openErr == nil {
			_ = r.RemoveAll(name)
			_ = r.Close()
		}
	}
	return filepath.Join(parent, name), cleanup, nil
}

// writeSpecDirIn writes files into a fresh directory under parent, inside
// root, and returns the new directory's name. Every create and write goes
// through root, so a parent a tenant replaced with a link cannot aim the
// token outside the tree root was opened on.
//
// PARENT EXISTS BECAUSE THE MOUNT POLICY IS DENY-BY-DEFAULT. Every bind-mount
// source is authorized against the host's projects root and allowed roots, so
// the directory is written beside the session's workspace, where the same
// grant that admits the workspace admits it.
func writeSpecDirIn(root *os.Root, parent string, files map[string][]byte) (string, error) {
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return "", &WorkspaceSpecMaterializeError{Message: "naming the spec directory failed", Cause: err}
	}
	name := workspaceSpecDirName + hex.EncodeToString(suffix)
	dir := filepath.Join(parent, name)
	// Mkdir, never MkdirAll: the directory must be new, so nothing already
	// at the name — a link included — is written through.
	if err := root.Mkdir(dir, workspaceSpecDirMode); err != nil {
		return "", &WorkspaceSpecMaterializeError{Message: "creating the spec directory failed", Cause: err}
	}
	cleanup := func() { _ = root.RemoveAll(dir) }
	if err := chmodConfinedDir(root, dir, workspaceSpecDirMode); err != nil {
		cleanup()
		return "", &WorkspaceSpecMaterializeError{Message: "sealing the spec directory failed", Cause: err}
	}
	for fileName, content := range files {
		if err := writeSpecFile(root, filepath.Join(dir, fileName), content); err != nil {
			cleanup()
			return "", &WorkspaceSpecMaterializeError{Message: "writing " + fileName + " failed", Cause: err}
		}
	}
	return name, nil
}

// writeSpecFile creates one spec file, exclusively, read-only to its owner.
func writeSpecFile(root *os.Root, path string, content []byte) error {
	file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, workspaceSpecFileMode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(content)
	return errors.Join(writeErr, file.Close())
}

// AllowedSignersFor is the allowed_signers content admitting signingKey for
// git commit signatures, and each retired key only for commits made before
// its retirement, or empty when there is no current key.
//
// THE PRINCIPAL IS "*" because the question the file answers is "was this
// signed by THE key", not "by whom": the attempt has one key, and the
// author's address is already stated by the commit itself.
//
// A RETIRED KEY CARRIES valid-before, which git checks against the commit's
// own time (ssh-keygen -Overify-time), so a commit the retired key made after
// its retirement reports "U" — a signature by a key the file does not admit —
// and is refused like any other stranger's.
func AllowedSignersFor(signingKey string, retired []RetiredSigningKey) string {
	key := strings.TrimSpace(signingKey)
	if key == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(`* namespaces="git" ` + key + "\n")
	for _, old := range retired {
		// A retired key that does not validate is left out: the file then
		// admits LESS than the history names, never more.
		if old.Validate() != nil {
			continue
		}
		public, err := old.AllowedSignersKey()
		if err != nil {
			continue
		}
		b.WriteString(`* namespaces="git",valid-before="` + old.RetiredAt.UTC().Format(allowedSignersTimeLayout) + `" ` + public + "\n")
	}
	return b.String()
}

// allowedSignersTimeLayout is the UTC timestamp form the allowed_signers
// "valid-before" option takes (ssh-keygen(1), ALLOWED SIGNERS).
const allowedSignersTimeLayout = "20060102150405Z"

// WorkspaceSpecMounts are the read-only mounts a container needs to act on a
// written spec: the spec directory, and the signing agent's socket when one
// was started for this spawn.
func WorkspaceSpecMounts(specDir, signingAgentSocket string) []container.ContainerMount {
	mounts := make([]container.ContainerMount, 0, 2)
	if specDir != "" {
		mounts = append(mounts, container.ContainerMount{Source: specDir, Target: WorkspaceSpecDir, ReadOnly: true})
	}
	if signingAgentSocket != "" {
		// READ-ONLY: the container asks the agent for signatures, and never
		// needs to write, replace or unlink the socket's pathname. A unix
		// socket is exempt from a read-only superblock's write check
		// (sb_permission covers regular files, directories and symlinks only),
		// so connect() still works — and it is the condition on which the
		// mount policy admits the daemon's sockets root at all.
		mounts = append(mounts, container.ContainerMount{Source: signingAgentSocket, Target: WorkspaceSigningAgentSocket, ReadOnly: true})
	}
	return mounts
}

// WorkspaceSSHCommand is the ssh invocation git makes for a checkout verified
// against the mounted known_hosts.
//
// StrictHostKeyChecking=yes, ALWAYS. It is not a tunable and there is no
// caller that may soften it: the whole point of pinning the key on the
// binding is that ssh refuses a host whose key is not the pinned one, and
// "accept-new" would silently restore trust-on-first-use for a worker that
// holds a signing agent's socket.
func WorkspaceSSHCommand(knownHostsPath string) string {
	return "ssh -o UserKnownHostsFile=" + knownHostsPath + " -o StrictHostKeyChecking=yes"
}

// ApplyWorkspaceSpec puts a decided workspace spec onto a spawn request that
// already names its workspace: the spec files on the workspace, for the
// executing host to write, and the environment variables naming their paths
// as the CONTAINER sees them. No credential value is ever put in the
// environment.
//
// The signing agent's socket, when there is one, is a DAEMON-host path and is
// mounted as it is; it is the one mount the executing host does not make.
func ApplyWorkspaceSpec(req *SpawnSessionRequest, files *WorkspaceSpecFiles, signingAgentSocket string) {
	if req == nil || req.Workspace == nil || files == nil {
		return
	}
	req.Workspace.Spec = files
	req.ExtraMounts = append(req.ExtraMounts, WorkspaceSpecMounts("", signingAgentSocket)...)
	if files.Spec.ForgeTokenFile != "" {
		req.ExtraMounts = append(req.ExtraMounts, WorkspaceCredentialMount())
	}
	if req.Env == nil {
		req.Env = make(map[string]string, 3)
	}
	req.Env[WorkspaceSpecEnv] = filepath.Join(WorkspaceSpecDir, WorkspaceSpecFile)
	if signingAgentSocket != "" {
		req.Env[WorkspaceSigningAgentEnv] = WorkspaceSigningAgentSocket
	}
	if files.Spec.KnownHostsFile != "" {
		req.Env[WorkspaceSSHCommandEnv] = WorkspaceSSHCommand(
			filepath.Join(WorkspaceSpecDir, files.Spec.KnownHostsFile))
	}
}

// WorkspaceCredentialMount is the credential tier's mount: a sized tmpfs at
// WorkspaceCredentialDir with no host source.
func WorkspaceCredentialMount() container.ContainerMount {
	return container.ContainerMount{
		Target:         WorkspaceCredentialDir,
		Type:           container.MountTypeTmpfs,
		TmpfsSizeBytes: WorkspaceCredentialTmpfsBytes,
	}
}

// =============================================================================
// Errors
// =============================================================================

// ErrWorkspaceSpecInvalid indicates a workspace spec the container could not
// act on.
var ErrWorkspaceSpecInvalid = errors.New("workspace spec: invalid")

// ErrWorkspaceSpecMaterialize indicates a spec that could not be written.
var ErrWorkspaceSpecMaterialize = errors.New("workspace spec: materialization failed")

// WorkspaceSpecInvalidError reports a spec that names no checkout the
// container could make.
type WorkspaceSpecInvalidError struct {
	Field   string
	Message string
}

// Error implements the error interface.
func (e *WorkspaceSpecInvalidError) Error() string {
	return ErrWorkspaceSpecInvalid.Error() + ": " + e.Field + " " + e.Message
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *WorkspaceSpecInvalidError) Unwrap() error { return ErrWorkspaceSpecInvalid }

// WorkspaceSpecMaterializeError reports a spec directory the daemon could not
// write.
type WorkspaceSpecMaterializeError struct {
	Message string
	Cause   error
}

// Error implements the error interface.
func (e *WorkspaceSpecMaterializeError) Error() string {
	return ErrWorkspaceSpecMaterialize.Error() + ": " + e.Message + ": " + e.Cause.Error()
}

// Unwrap returns the sentinel and the cause for errors.Is/As support.
func (e *WorkspaceSpecMaterializeError) Unwrap() []error {
	return []error{ErrWorkspaceSpecMaterialize, e.Cause}
}
