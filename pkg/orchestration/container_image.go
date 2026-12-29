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
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// =============================================================================
// Image lifecycle — build, inspect, tag, push and one-shot runs
// =============================================================================
//
// The sandbox spawns containers FROM images; these operations MAKE them. They
// live on ExecContainerRuntime rather than in a second docker client because
// the engine a worker image is built on has to be the engine the workers are
// spawned on, and this is the one type that already knows which engine that
// is (docker or podman, detected once at startup).
//
// NONE OF THIS IS ON THE ContainerRuntime INTERFACE. The spawn path needs none
// of it, and the one consumer that does — the Software Factory worker image
// refresh (pkg/sdlc/workerimage) — names the narrow interface it needs. A
// remote fleet node's runtime therefore never grows a build surface.
//
// EVERY INVOCATION GOES THROUGH runImageCommand, a field for the same reason
// ExecContainerRuntime.inspect is one: the argv each operation builds and the
// output each one parses are the parts worth proving, and neither needs an
// engine installed to be proved.

// ImageBuildSpec describes one image build.
type ImageBuildSpec struct {
	// Dockerfile is the build definition, handed to the engine on stdin.
	//
	// THE BUILD CONTEXT IS EMPTY. A Dockerfile that COPYs from its context
	// cannot be built this way, and that is the point: the only inputs are the
	// Dockerfile, the build arguments and what its own RUN steps fetch, so the
	// image is a function of exactly what the caller passed.
	Dockerfile []byte

	// Tags are the references the built image is tagged with. At least one is
	// required: an untagged image is garbage the next prune removes.
	Tags []string

	// BuildArgs are passed as --build-arg KEY=VALUE.
	BuildArgs map[string]string

	// Labels are passed as --label KEY=VALUE, on top of any LABEL the
	// Dockerfile declares.
	Labels map[string]string

	// Pull re-resolves the base images (--pull), so a rebuild takes the base
	// image's security updates rather than whatever this host cached.
	Pull bool
}

// ImageInfo is what an inspect reports about one local image.
type ImageInfo struct {
	// ID is the engine's local image ID ("sha256:<hex>"): the identity a
	// container records and the value a gate pins to.
	ID string

	// Labels are the image's configuration labels.
	Labels map[string]string

	// RepoDigests are the "repository@sha256:<hex>" manifest digests the image
	// is known by in registries it was pushed to or pulled from.
	RepoDigests []string
}

// ImageRunSpec is one foreground, auto-removed container run whose output is
// captured. It is how an image is PROBED: the command's exit status and output
// are the answer, so a non-zero exit is reported on the result rather than
// raised as an error.
type ImageRunSpec struct {
	// Image is the reference to run — a tag, or an image ID to pin the run to
	// exactly one build.
	Image string

	// User is the --user uid:gid the command runs as. Empty takes the image's.
	User string

	// Env is the command's environment, written to a private 0600 env file
	// rather than to argv.
	Env map[string]string

	// NetworkNone runs the command with --network none.
	NetworkNone bool

	// Mounts are bind mounts, in the spawn path's own shape.
	Mounts []ContainerMount

	// Command is the argv run in place of the image's command. Required.
	Command []string

	// Security, when set, runs the command under that sandbox policy —
	// rendered by SandboxSecurity.Apply and ContainerSpec.PrivilegeRunArgs,
	// the same two calls a spawn makes — so a probe proves the boundary a
	// worker actually runs under rather than a copy of it.
	Security *SandboxSecurity

	// Stdin is fed to the command's standard input (the run gains -i). Nil
	// runs it with none.
	Stdin []byte
}

// RegistryAuth is the credential a push logs in with.
//
// It is used for one push and nothing else: the login is written to a private
// client configuration directory created for that push and removed after it,
// so the host's own engine configuration never holds it.
type RegistryAuth struct {
	// Username is the registry account.
	Username string

	// Secret is the account's password or token.
	Secret []byte `json:"secret,omitempty"`
}

// imageCommand is one engine invocation.
type imageCommand struct {
	// Args are the engine's arguments, the binary excluded.
	Args []string

	// Stdin is fed to the process when non-nil.
	Stdin []byte
}

// imageCommandResult is what one invocation produced. A non-zero exit is
// carried here; an error from the runner means the process could not be run
// at all.
type imageCommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// imageCommandRunner runs one engine invocation.
type imageCommandRunner func(ctx context.Context, command string, cmd imageCommand) (imageCommandResult, error)

// execImageCommand is the production runner: the engine binary, exec'd.
func execImageCommand(ctx context.Context, command string, cmd imageCommand) (imageCommandResult, error) {
	proc := exec.CommandContext(ctx, command, cmd.Args...)
	var stdout, stderr bytes.Buffer
	proc.Stdout = &stdout
	proc.Stderr = &stderr
	if cmd.Stdin != nil {
		proc.Stdin = bytes.NewReader(cmd.Stdin)
	}
	err := proc.Run()
	result := imageCommandResult{Stdout: stdout.String(), Stderr: stderr.String()}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return result, nil
	case errors.As(err, &exitErr) && ctx.Err() == nil:
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	default:
		return result, err
	}
}

// imageRunner returns the runner this runtime drives the engine through.
func (r *ExecContainerRuntime) imageRunner() imageCommandRunner {
	if r.runImageCommand != nil {
		return r.runImageCommand
	}
	return execImageCommand
}

// BuildImage builds spec and returns the built image's local ID.
//
// The ID is read from the engine's --iidfile rather than parsed from its
// progress output, which differs between docker's two builders and podman.
func (r *ExecContainerRuntime) BuildImage(ctx context.Context, spec *ImageBuildSpec) (string, error) {
	if err := validateImageBuildSpec(spec); err != nil {
		return "", err
	}
	r.retryPendingRefs(ctx)
	workDir, err := os.MkdirTemp("", "quicbaas-image-build-")
	if err != nil {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	defer func() {
		if removeErr := os.RemoveAll(workDir); removeErr != nil {
			r.logger.Warnf("container build: remove scratch directory %s: %v", workDir, removeErr)
		}
	}()
	contextDir := filepath.Join(workDir, "context")
	if err := os.Mkdir(contextDir, 0o700); err != nil {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	iidFile := filepath.Join(workDir, "iid")
	buildRef, err := newBuildRef()
	if err != nil {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	// The engine can apply buildRef and still fail the command (cancelled
	// after export, an iidfile it could not write), so the cleanup is
	// registered before the build runs, and runs on every return that has
	// not already removed it.
	buildRefRemoved := false
	defer func() {
		if !buildRefRemoved {
			r.removeBuildRef(ctx, buildRef)
		}
	}()

	args := buildImageArgs(spec, iidFile, contextDir, buildRef)
	r.logger.Infof("container build: %s %s", r.command, strings.Join(spec.Tags, " "))
	result, err := r.imageRunner()(ctx, r.command, imageCommand{Args: args, Stdin: spec.Dockerfile})
	if err != nil {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	if result.ExitCode != 0 {
		return "", &container.ImageBuildError{
			Tags:  spec.Tags,
			Cause: &CommandError{Command: r.command, Op: "build", Output: strings.TrimSpace(result.Stderr)},
		}
	}
	id, err := os.ReadFile(iidFile) // #nosec G304 -- a path this function created under its own temp dir.
	if err != nil {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	if strings.TrimSpace(string(id)) == "" {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: errImageBuildNoID}
	}
	// The iidfile is the BUILDER's name for the image, which is not always
	// the engine's: under docker's containerd image store BuildKit writes the
	// config digest while the daemon keys the image by its manifest digest,
	// so `docker tag <iid> ...` answers "No such image" (#1801). The ID this
	// function returns is the one the engine resolves, read back from a tag
	// only this build applied.
	info, err := r.InspectImage(ctx, buildRef)
	if err != nil {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	// Before buildRef can be removed, the image gets a reference named by its
	// own ID. Any process sharing the engine (another daemon building the
	// same tag) may move the spec's tags to another image at any moment, but
	// no one can point idRef at another image: it names this one by content.
	// So buildRef is never the image's last reference, and `image rm` only
	// untags it.
	// The reference is this build's own (a nonce in its repository), so
	// releasing it never removes the reference of another build, in this
	// runtime or another process, that returned the same image.
	nonce, err := newBuildNonce()
	if err != nil {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	idRef, err := buildIDRef(nonce, info.ID)
	if err != nil {
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	if err := r.TagImage(ctx, buildRef, idRef); err != nil {
		// The engine may have applied idRef before the command failed
		// (cancelled after the tag landed), so it is removed all the same.
		r.dropIDRef(ctx, idRef)
		return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
	}
	for _, tag := range spec.Tags {
		if err := r.TagImage(ctx, buildRef, tag); err != nil {
			// The build failed and returns no ID: nothing needs the image.
			r.dropIDRef(ctx, idRef)
			return "", &container.ImageBuildError{Tags: spec.Tags, Cause: err}
		}
	}
	r.removeBuildRef(ctx, buildRef)
	buildRefRemoved = true
	r.keepIDRef(info.ID, idRef)
	return info.ID, nil
}

// keepIDRef records a returned build's own idRef under the image ID. It stays
// while the caller uses the ID (another process may have moved the requested
// tags, leaving idRef the image's last reference), until a ReleaseImage of
// the ID removes it. It is never released
// by checking the tags first: a tag can move between the check and the
// removal, deleting the image the caller holds.
func (r *ExecContainerRuntime) keepIDRef(id, idRef string) {
	r.keptMu.Lock()
	defer r.keptMu.Unlock()
	if r.keptIDRefs == nil {
		r.keptIDRefs = make(map[string][]string)
	}
	r.keptIDRefs[id] = append(r.keptIDRefs[id], idRef)
}

// dropIDRef removes one build-ID reference this runtime applied. A removal
// the engine refused is queued in pendingRefs and retried by the next
// BuildImage or ReleaseImage, so a transient failure does not retain the
// image for ever.
func (r *ExecContainerRuntime) dropIDRef(ctx context.Context, idRef string) {
	if err := r.removeRef(ctx, idRef, "build-ID tag"); err != nil {
		r.keptMu.Lock()
		r.pendingRefs = append(r.pendingRefs, idRef)
		r.keptMu.Unlock()
	}
}

// retryPendingRefs retries every queued build-ID reference removal, keeping
// only those that fail again. A reference the engine no longer has counts as
// removed.
func (r *ExecContainerRuntime) retryPendingRefs(ctx context.Context) {
	r.keptMu.Lock()
	pending := r.pendingRefs
	r.pendingRefs = nil
	r.keptMu.Unlock()
	var failed []string
	for _, ref := range pending {
		if err := r.removeRef(ctx, ref, "build-ID tag"); err != nil {
			failed = append(failed, ref)
		}
	}
	if len(failed) > 0 {
		r.keptMu.Lock()
		r.pendingRefs = append(r.pendingRefs, failed...)
		r.keptMu.Unlock()
	}
}

// ReleaseImage tells the runtime the caller is done with an ID BuildImage
// returned. Each release removes exactly one build-ID reference one of this
// runtime's builds applied to the ID, never another build's or another
// process's; an image no other reference names is deleted with it. An ID this runtime holds no reference for, or one that is
// not a digest, is a no-op.
func (r *ExecContainerRuntime) ReleaseImage(ctx context.Context, id string) {
	r.retryPendingRefs(ctx)
	r.keptMu.Lock()
	refs := r.keptIDRefs[id]
	if len(refs) == 0 {
		r.keptMu.Unlock()
		return
	}
	// Oldest first: any of the refs is one of this runtime's own, and each
	// release takes exactly one.
	idRef := refs[0]
	if len(refs) == 1 {
		delete(r.keptIDRefs, id)
	} else {
		r.keptIDRefs[id] = refs[1:]
	}
	r.keptMu.Unlock()
	r.dropIDRef(ctx, idRef)
}

// buildIDRepository is the repository of the reference that names a built
// image by its own ID, so it can only ever point at that image (see
// BuildImage).
const buildIDRepository = "quicbaas-build-id"

// buildIDPattern is the hex of a sha256 image ID, the tag of a buildIDRef.
var buildIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// errImageIDNotDigest reports an engine that named its built image by
// something other than a sha256 digest, which no reference can be named by.
var errImageIDNotDigest = errors.New("the engine named the built image by something other than a sha256 digest")

// buildIDRef returns quicbaas-build-id/<nonce>:<64 hex characters> for an
// image ID of the form sha256:<hex> (docker) or <hex> (podman).
func buildIDRef(nonce, id string) (string, error) {
	digest := strings.TrimPrefix(id, "sha256:")
	if !buildIDPattern.MatchString(digest) {
		return "", errImageIDNotDigest
	}
	return buildIDRepository + "/" + nonce + ":" + digest, nil
}

// newBuildNonce returns 8 random bytes in lowercase hex: the part of a
// build-ID reference that makes it this build's own.
func newBuildNonce() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// errImageBuildNoID reports an engine that succeeded without naming the image
// it built.
var errImageBuildNoID = errors.New("the engine reported success but wrote no image ID")

// validateImageBuildSpec refuses a build that could not produce a usable image.
func validateImageBuildSpec(spec *ImageBuildSpec) error {
	switch {
	case spec == nil:
		return &InputValidationError{Field: "spec", Message: "cannot be nil"}
	case len(bytes.TrimSpace(spec.Dockerfile)) == 0:
		return &InputValidationError{Field: "dockerfile", Message: "cannot be empty"}
	case len(spec.Tags) == 0:
		return &InputValidationError{Field: "tags", Message: "at least one tag is required; an untagged image is pruned"}
	}
	for _, tag := range spec.Tags {
		if strings.TrimSpace(tag) == "" {
			return &InputValidationError{Field: "tags", Message: "a tag cannot be empty"}
		}
	}
	return nil
}

// buildImageArgs is the build's argv, in a stable order so two builds of one
// spec are the same invocation.
func buildImageArgs(spec *ImageBuildSpec, iidFile, contextDir, buildRef string) []string {
	args := []string{"build", "--file", "-", "--iidfile", iidFile}
	if spec.Pull {
		args = append(args, "--pull")
	}
	// Only the build's private tag: the spec's tags are applied after the
	// build has pinned its image by ID, so a concurrent build moving them
	// cannot leave the private tag as the image's last reference.
	args = append(args, "--tag", buildRef)
	for _, key := range sortedKeys(spec.BuildArgs) {
		args = append(args, "--build-arg", key+"="+spec.BuildArgs[key])
	}
	for _, key := range sortedKeys(spec.Labels) {
		args = append(args, "--label", key+"="+spec.Labels[key])
	}
	return append(args, contextDir)
}

// buildTempRepository is the repository of the reference each build applies
// to its image alone, so the build can read back the ID it produced.
const buildTempRepository = "quicbaas-build-tmp"

// newBuildRef returns a reference unique to one build:
// quicbaas-build-tmp:<32 lowercase hex characters from crypto/rand>.
func newBuildRef() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return buildTempRepository + ":" + hex.EncodeToString(b[:]), nil
}

// removeBuildRef untags the temporary reference a build applied. On success
// the image keeps the reference BuildImage named it by its ID, so the
// removal only untags; on a failed build the image may go with it, which is
// what an untagged failed build should do. Its context is its own, bounded
// by oneShotCleanupTimeout, so it runs after the caller's is cancelled. A
// failure is logged and queued for retry; it never fails the build.
func (r *ExecContainerRuntime) removeBuildRef(parent context.Context, ref string) {
	if err := r.removeRef(parent, ref, "temporary tag"); err != nil {
		// removeRef has logged it; the next build or ReleaseImage retries it.
		r.keptMu.Lock()
		r.pendingRefs = append(r.pendingRefs, ref)
		r.keptMu.Unlock()
	}
}

// removeRef untags ref, a reference this package applied; what names it in
// the log. A reference already gone is not an error.
func (r *ExecContainerRuntime) removeRef(parent context.Context, ref, what string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), oneShotCleanupTimeout)
	defer cancel()
	result, err := r.imageRunner()(ctx, r.command, imageCommand{Args: []string{"image", "rm", ref}})
	switch {
	case err != nil:
		r.logger.Warnf("container build: remove %s %s: %v", what, ref, err)
		return err
	case result.ExitCode != 0 && isImageNotFoundOutput(result.Stderr):
		// A build that failed before it tagged, or a tag already removed.
		return nil
	case result.ExitCode != 0:
		// The engine's text is not logged: stderr can carry credentials.
		r.logger.Warnf("container build: remove %s %s exited %d (%d bytes of output withheld)",
			what, ref, result.ExitCode, len(result.Stderr))
		return &CommandError{Command: r.command, Op: "image rm"}
	}
	return nil
}

// InspectImage reports a local image's ID, labels and repository digests. An
// image this host does not hold is an ImageNotFoundError.
func (r *ExecContainerRuntime) InspectImage(ctx context.Context, image string) (*ImageInfo, error) {
	if strings.TrimSpace(image) == "" {
		return nil, &InputValidationError{Field: "image", Message: "cannot be empty"}
	}
	result, err := r.imageRunner()(ctx, r.command, imageCommand{Args: []string{"image", "inspect", image}})
	if err != nil {
		return nil, &container.ImageInspectError{Image: image, Cause: err}
	}
	if result.ExitCode != 0 {
		if isImageNotFoundOutput(result.Stderr) {
			return nil, &container.ImageNotFoundError{Image: image}
		}
		return nil, &container.ImageInspectError{
			Image: image,
			Cause: &CommandError{Command: r.command, Op: "image inspect", Output: strings.TrimSpace(result.Stderr)},
		}
	}
	return parseImageInspect(image, result.Stdout)
}

// imageInspectRecord is the part of an engine's image inspect document this
// package reads. docker and podman agree on every field named here.
type imageInspectRecord struct {
	ID          string   `json:"Id"`
	RepoDigests []string `json:"RepoDigests"`
	Config      struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
}

// parseImageInspect decodes an inspect document: a JSON array holding one
// record per reference asked about.
func parseImageInspect(image, out string) (*ImageInfo, error) {
	var records []imageInspectRecord
	if err := json.Unmarshal([]byte(out), &records); err != nil {
		return nil, &container.ImageInspectError{Image: image, Cause: err}
	}
	if len(records) == 0 || strings.TrimSpace(records[0].ID) == "" {
		return nil, &container.ImageNotFoundError{Image: image}
	}
	record := records[0]
	labels := record.Config.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	return &ImageInfo{ID: record.ID, Labels: labels, RepoDigests: record.RepoDigests}, nil
}

// isImageNotFoundOutput recognises the engines' own words for a missing
// image, and nothing looser — see isNotFoundOutput for why.
func isImageNotFoundOutput(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "no such image") || strings.Contains(lower, "image not known")
}

// tagFailureReasons maps a lower-cased fragment of an engine's tag refusal
// to the fixed phrase ImageTagError renders, in match order.
var tagFailureReasons = []struct{ fragment, reason string }{
	{"no such image", "no such image"},
	{"image not known", "no such image"},
	{"invalid reference format", "invalid reference format"},
	{"permission denied", "permission denied"},
	{"cannot connect to the docker daemon", "engine unreachable"},
	{"connection refused", "engine unreachable"},
}

// classifyTagFailure returns the fixed phrase for the engine's stderr, or ""
// when none matches. It never returns engine text.
func classifyTagFailure(stderr string) string {
	lower := strings.ToLower(stderr)
	for _, c := range tagFailureReasons {
		if strings.Contains(lower, c.fragment) {
			return c.reason
		}
	}
	return ""
}

// TagImage adds target as a reference to the image source names.
func (r *ExecContainerRuntime) TagImage(ctx context.Context, source, target string) error {
	if strings.TrimSpace(source) == "" {
		return &InputValidationError{Field: "source", Message: "cannot be empty"}
	}
	if strings.TrimSpace(target) == "" {
		return &InputValidationError{Field: "target", Message: "cannot be empty"}
	}
	result, err := r.imageRunner()(ctx, r.command, imageCommand{Args: []string{"tag", source, target}})
	if err != nil {
		return &container.ImageTagError{Source: source, Target: target, Cause: err}
	}
	if result.ExitCode != 0 {
		stderr := strings.TrimSpace(result.Stderr)
		return &container.ImageTagError{
			Source: source, Target: target,
			Reason: classifyTagFailure(stderr),
			Cause:  &CommandError{Command: r.command, Op: "tag", Output: stderr},
		}
	}
	return nil
}

// PushImage pushes image to its registry and returns the manifest digest the
// registry stored it under ("sha256:<hex>").
//
// auth, when non-nil, is logged in to a PRIVATE client configuration created
// for this push and deleted after it; nil pushes with whatever credentials the
// engine's own configuration already holds for the registry.
func (r *ExecContainerRuntime) PushImage(ctx context.Context, image string, auth *RegistryAuth) (string, error) {
	if strings.TrimSpace(image) == "" {
		return "", &InputValidationError{Field: "image", Message: "cannot be empty"}
	}
	dialect, ok := registryDialects[r.command]
	if !ok {
		return "", &container.ImagePushError{Image: image, Cause: &container.ContainerRuntimeNotAvailableError{
			Message: r.command + " has no registry push support in this build",
		}}
	}
	workDir, err := os.MkdirTemp("", "quicbaas-image-push-")
	if err != nil {
		return "", &container.ImagePushError{Image: image, Cause: err}
	}
	defer func() {
		if removeErr := os.RemoveAll(workDir); removeErr != nil {
			r.logger.Warnf("container push: remove scratch directory %s: %v", workDir, removeErr)
		}
	}()

	var configArgs []string
	if auth != nil {
		if configArgs, err = r.registryLogin(ctx, dialect, workDir, RegistryHost(image), auth); err != nil {
			return "", &container.ImagePushError{Image: image, Cause: err}
		}
	}

	digestFile := filepath.Join(workDir, "digest")
	args := dialect.pushArgs(configArgs, image, digestFile)
	r.logger.Infof("container push: %s %s", r.command, image)
	result, err := r.imageRunner()(ctx, r.command, imageCommand{Args: args})
	if err != nil {
		return "", &container.ImagePushError{Image: image, Cause: err}
	}
	if result.ExitCode != 0 {
		return "", &container.ImagePushError{
			Image: image,
			Cause: &CommandError{Command: r.command, Op: "push", Output: strings.TrimSpace(result.Stderr)},
		}
	}
	digest, err := dialect.readDigest(result.Stdout, digestFile)
	if err != nil {
		return "", &container.ImagePushError{Image: image, Cause: err}
	}
	if err := ValidateImageDigest(digest); err != nil {
		return "", &container.ImagePushError{Image: image, Cause: err}
	}
	return digest, nil
}

// registryLogin logs auth in to host under a private configuration in dir and
// returns the arguments that point a later invocation at that configuration.
func (r *ExecContainerRuntime) registryLogin(ctx context.Context, dialect registryDialect, dir, host string, auth *RegistryAuth) ([]string, error) {
	if strings.TrimSpace(auth.Username) == "" || len(auth.Secret) == 0 {
		return nil, &InputValidationError{Field: "auth", Message: "a registry login needs a username and a secret"}
	}
	configArgs := dialect.configArgs(dir)
	args := dialect.loginArgs(configArgs, host, auth.Username)
	result, err := r.imageRunner()(ctx, r.command, imageCommand{Args: args, Stdin: auth.Secret})
	if err != nil {
		return nil, &container.RegistryLoginError{Registry: host, Cause: err}
	}
	if result.ExitCode != 0 {
		return nil, &container.RegistryLoginError{
			Registry: host,
			Cause:    &CommandError{Command: r.command, Op: "login", Output: strings.TrimSpace(result.Stderr)},
		}
	}
	return configArgs, nil
}

// registryDialect is how one engine spells a private login and a push that
// reports its digest. docker and podman differ in both.
type registryDialect struct {
	// configArgs points an invocation at a private client configuration
	// rooted in dir.
	configArgs func(dir string) []string

	// loginArgs is a --password-stdin login under that configuration.
	loginArgs func(configArgs []string, host, username string) []string

	// pushArgs is the push under that configuration.
	pushArgs func(configArgs []string, image, digestFile string) []string

	// readDigest extracts the pushed manifest digest.
	readDigest func(stdout, digestFile string) (string, error)
}

// registryDialects maps an engine binary to its dialect.
var registryDialects = map[string]registryDialect{
	RuntimeDocker: {
		// docker's configuration directory is a GLOBAL flag, so it precedes
		// the subcommand.
		configArgs: func(dir string) []string { return []string{"--config", dir} },
		loginArgs: func(configArgs []string, host, username string) []string {
			return append(append([]string{}, configArgs...), "login", "--username", username, "--password-stdin", host)
		},
		pushArgs: func(configArgs []string, image, _ string) []string {
			return append(append([]string{}, configArgs...), "push", image)
		},
		readDigest: func(stdout, _ string) (string, error) { return parsePushDigest(stdout) },
	},
	RuntimePodman: {
		// podman's is an --authfile on each subcommand, and its push writes
		// the digest to a file rather than printing it.
		configArgs: func(dir string) []string { return []string{"--authfile", filepath.Join(dir, "auth.json")} },
		loginArgs: func(configArgs []string, host, username string) []string {
			return append(append([]string{"login"}, configArgs...), "--username", username, "--password-stdin", host)
		},
		pushArgs: func(configArgs []string, image, digestFile string) []string {
			return append(append([]string{"push"}, configArgs...), "--digestfile", digestFile, image)
		},
		readDigest: func(_, digestFile string) (string, error) {
			raw, err := os.ReadFile(digestFile) // #nosec G304 -- a path PushImage created under its own temp dir.
			if err != nil {
				return "", err
			}
			return strings.TrimSpace(string(raw)), nil
		},
	},
}

// pushDigestPattern matches the line docker prints when a push completes:
// "<tag>: digest: sha256:<hex> size: <n>".
var pushDigestPattern = regexp.MustCompile(`digest: (sha256:[a-f0-9]{64})`)

// errPushNoDigest reports a push that succeeded without naming its digest.
var errPushNoDigest = errors.New("the push succeeded but reported no manifest digest")

// parsePushDigest reads the manifest digest from docker push's output. The
// LAST match wins: a push of several tags reports each, and the one asked
// about is the one printed last.
func parsePushDigest(stdout string) (string, error) {
	matches := pushDigestPattern.FindAllStringSubmatch(stdout, -1)
	if len(matches) == 0 {
		return "", errPushNoDigest
	}
	return matches[len(matches)-1][1], nil
}

// RegistryHost is the registry an image reference names: its first path
// component when that looks like a host (it carries a dot or a port, or is
// "localhost"), and Docker Hub otherwise.
func RegistryHost(image string) string {
	repository := ImageRepository(image)
	first, _, found := strings.Cut(repository, "/")
	if found && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "docker.io"
}

// RunImage runs spec.Command in a fresh, auto-removed container and reports
// what it did. A non-zero exit is on the result; an error means the run could
// not be made at all.
func (r *ExecContainerRuntime) RunImage(ctx context.Context, spec *ImageRunSpec) (*ExecResult, error) {
	if spec == nil {
		return nil, &InputValidationError{Field: "spec", Message: "cannot be nil"}
	}
	if strings.TrimSpace(spec.Image) == "" {
		return nil, &InputValidationError{Field: "image", Message: "cannot be empty"}
	}
	if len(spec.Command) == 0 {
		return nil, &InputValidationError{Field: "command", Message: "cannot be empty"}
	}
	for i, m := range spec.Mounts {
		if err := m.Validate(); err != nil {
			return nil, &InputValidationError{Field: "mounts[" + intToStr(i) + "]", Message: err.Error()}
		}
	}
	boundary, err := sandboxRunArgs(spec.Security)
	if err != nil {
		return nil, err
	}
	envFile, err := writeContainerEnvFile(spec.Env)
	if err != nil {
		return nil, err
	}
	if envFile.Cleanup != nil {
		defer envFile.Cleanup()
	}
	suffix, err := generateContainerID()
	if err != nil {
		return nil, &container.ContainerStartError{Image: spec.Image, Cause: err}
	}
	name := oneShotContainerPrefix + suffix
	args := runImageArgs(spec, name, envFile.Path, boundary)
	result, err := r.imageRunner()(ctx, r.command, imageCommand{Args: args, Stdin: spec.Stdin})
	if err != nil || ctx.Err() != nil {
		// A cancelled run killed the engine CLIENT, not the container: --rm
		// removes a container when IT exits, and a hung probe never does.
		// Remove it by name on a context of its own — the caller's is the
		// one that just ended — bounded so a wedged engine cannot hold the
		// caller forever.
		r.removeOneShot(ctx, name)
	}
	if err != nil {
		return nil, &container.ContainerStartError{Image: spec.Image, Cause: err}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, &container.ContainerStartError{Image: spec.Image, Cause: ctxErr}
	}
	return &ExecResult{ExitCode: result.ExitCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
}

// oneShotContainerPrefix names every container RunImage starts, so a leftover
// one is recognisable on the host.
const oneShotContainerPrefix = "quicbaas-oneshot-"

// oneShotCleanupTimeout bounds the forced removal of a one-shot container
// whose run was cut short.
const oneShotCleanupTimeout = 30 * time.Second

// removeOneShot force-removes the named one-shot container on a context
// detached from parent's cancellation and bounded by oneShotCleanupTimeout.
// A container already gone (the run finished and --rm removed it) is not a
// failure; anything else is logged, because the run's own error is the one
// the caller must see.
func (r *ExecContainerRuntime) removeOneShot(parent context.Context, name string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), oneShotCleanupTimeout)
	defer cancel()
	result, err := r.imageRunner()(ctx, r.command, imageCommand{Args: []string{"rm", "--force", name}})
	switch {
	case err != nil:
		r.logger.Warnf("one-shot container %s may still be running: rm --force: %v", name, err)
	case result.ExitCode != 0 && !isNotFoundOutput(result.Stderr):
		r.logger.Warnf("one-shot container %s may still be running: rm --force exited %d: %s",
			name, result.ExitCode, strings.TrimSpace(result.Stderr))
	}
}

// sandboxRunArgs renders policy's run flags exactly as a spawn would; a nil
// policy renders none.
func sandboxRunArgs(policy *SandboxSecurity) ([]string, error) {
	if policy == nil {
		return nil, nil
	}
	spec := &ContainerSpec{}
	if err := policy.Apply(spec); err != nil {
		return nil, err
	}
	return spec.PrivilegeRunArgs(), nil
}

// runImageArgs is a one-shot run's argv; name is the container's name, and
// boundary is the sandbox flags, placed before the image.
func runImageArgs(spec *ImageRunSpec, name, envFile string, boundary []string) []string {
	args := []string{"run", "--rm"}
	if spec.Stdin != nil {
		args = append(args, "-i")
	}
	args = append(args, "--name", name)
	if spec.User != "" {
		args = append(args, "--user", spec.User)
	}
	if spec.NetworkNone {
		args = append(args, "--network", "none")
	}
	if envFile != "" {
		args = append(args, "--env-file", envFile)
	}
	for _, m := range spec.Mounts {
		volume := m.Source + ":" + m.Target
		if m.ReadOnly {
			volume += ":ro"
		}
		args = append(args, "-v", volume)
	}
	args = append(args, boundary...)
	args = append(args, spec.Image)
	return append(args, spec.Command...)
}
