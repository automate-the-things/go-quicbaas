//go:build integration

package multiprotocol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/certfixture"
	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// registryTransports are the transports that carry the OCI registry's /v2
// exchange: REST and QUIC as the HTTP request itself, gRPC and the Unix
// socket through OCIRegistryService.Exchange. MCP has no registry path.
var registryTransports = []cli.Transport{
	cli.TransportREST,
	cli.TransportGRPC,
	cli.TransportQUIC,
	cli.TransportUnix,
}

// registryTenant is the tenant the test workload identity belongs to. A
// workload reaches only the repositories under its tenant, so every test
// repository is named <registryTenant>/<name>.
const registryTenant = "itest-registry"

// otherTenant is a second tenant, whose workload must be refused
// registryTenant's repositories.
const otherTenant = "itest-registry-other"

const (
	ociManifestMediaType = "application/vnd.oci.image.manifest.v1+json"
	ociConfigMediaType   = "application/vnd.oci.image.config.v1+json"
	ociLayerMediaType    = "application/vnd.oci.image.layer.v1.tar+gzip"
	sbomArtifactType     = "application/vnd.example.sbom.v1+json"
)

// registryDigest is the JSON `quicbaas image blob push` and `image manifest
// put|get --out` print.
type registryDigest struct {
	Digest    string `json:"digest"`
	MediaType string `json:"mediaType"`
	Subject   string `json:"subject"`
	Size      int    `json:"size"`
}

// registryReferrers is the JSON `quicbaas image referrers` prints.
type registryReferrers struct {
	Descriptors []struct {
		Digest       string `json:"digest"`
		MediaType    string `json:"mediaType"`
		ArtifactType string `json:"artifactType"`
	} `json:"descriptors"`
	FiltersApplied bool `json:"filtersApplied"`
}

// workloadCredential issues a workload (service) certificate for name in
// registryTenant from the fixture CA the daemons trust, writes it under
// t.TempDir() and returns the CLI flags that present it.
func workloadCredential(t *testing.T, name string) []string {
	t.Helper()
	return workloadCredentialIn(t, registryTenant, name)
}

// workloadCredentialIn is workloadCredential for a workload of tenant.
func workloadCredentialIn(t *testing.T, tenant, name string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	authority, err := helpers.FixtureAuthority(ctx)
	require.NoError(t, err, "open the fixture CA")
	issued, err := authority.IssueWorkload(ctx, certfixture.WorkloadFixture{Name: name, TenantID: tenant})
	require.NoError(t, err, "issue the workload credential")
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
	require.NoError(t, os.WriteFile(certPath, issued.CertificatePEM, 0o600))
	require.NoError(t, os.WriteFile(keyPath, issued.PrivateKeyPEM, 0o600))
	return []string{"--tls-cert", certPath, "--tls-key", keyPath}
}

// startRegistryDaemon starts a second quicbaasd on the package daemon's
// fixture certificates with oci_registry.allow_unattested set, and stops it
// when t ends. It stands in for an attested workload until go-xkms peergate
// supplies the node's attestor: the package daemon keeps the default, where
// attestation is required.
func startRegistryDaemon(t *testing.T) *daemon {
	t.Helper()
	return startRegistryDaemonWith(t)
}

// startRegistryDaemonWith is startRegistryDaemon with settings appended to
// the daemon's oci_registry block, each a "key: value" line.
func startRegistryDaemonWith(t *testing.T, settings ...string) *daemon {
	t.Helper()
	require.NotNil(t, packageDaemon, "the package daemon is not running")
	root, err := os.MkdirTemp("", "qbreg")
	require.NoError(t, err)
	block := "\noci_registry:\n  allow_unattested: true\n"
	for _, setting := range settings {
		block += "  " + setting + "\n"
	}
	d, err := startDaemon(root, packageDaemon.certsDir, block)
	t.Cleanup(func() {
		if d != nil {
			if t.Failed() {
				d.printLogTail()
			}
			assert.NoError(t, d.stop(), "stop the registry daemon")
		}
		_ = os.RemoveAll(root)
	})
	require.NoError(t, err, "start the registry daemon")
	return d
}

// address is d's address for transport, in the form cli.GetTransportConfigs
// gives the package daemon's.
func (d *daemon) address(transport cli.Transport) string {
	switch transport {
	case cli.TransportREST:
		return fmt.Sprintf("https://127.0.0.1:%d", d.restPort)
	case cli.TransportGRPC:
		return fmt.Sprintf("127.0.0.1:%d", d.grpcPort)
	case cli.TransportQUIC:
		return fmt.Sprintf("127.0.0.1:%d", d.restPort)
	case cli.TransportUnix:
		return d.socket
	case cli.TransportMCP:
		return fmt.Sprintf("https://127.0.0.1:%d/mcp", d.mcpPort)
	}
	return ""
}

// imageCommand is a `quicbaas image` command presenting credential.
func imageCommand(name string, credential []string, args ...string) cli.CommandDef {
	return cli.CommandDef{Name: name, Args: append(append([]string{"image"}, args...), credential...)}
}

// runImage runs an image command that must succeed and returns its stdout.
func runImage(t *testing.T, runner *cli.TestRunner, transport cli.Transport, cmd cli.CommandDef) string {
	t.Helper()
	stdout, stderr, err := runner.Run(cmd)
	require.NoError(t, err, "[%s] %s: stdout=%s stderr=%s", transport, cmd.Name, stdout, stderr)
	return stdout
}

func sha256Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// writeTemp writes content to a file named name under dir.
func writeTemp(t *testing.T, dir, name string, content []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, content, 0o600))
	return p
}

// TestOCIRegistry_PushPullReferrers drives an image through the node's OCI
// registry with the CLI on every transport that carries /v2: blobs and a
// tagged manifest pushed and pulled back byte for byte, and an SBOM manifest
// whose subject is the image listed by the referrers API, with and without
// an artifactType filter. The caller is a verified workload identity (mTLS
// with a service SPIFFE ID); blobs and metadata go through the node's
// object-storage service.
func TestOCIRegistry_PushPullReferrers(t *testing.T) {
	d := startRegistryDaemon(t)
	credential := workloadCredential(t, "pusher")
	intruder := workloadCredentialIn(t, otherTenant, "intruder")

	for _, transport := range registryTransports {
		t.Run(string(transport), func(t *testing.T) {
			runner := cli.NewTestRunner(t, transport, d.address(transport))
			dir := t.TempDir()
			repo := registryTenant + "/" + cli.UniqueKey(string(transport))

			layer := []byte("layer bytes for " + repo)
			config := []byte(`{"architecture":"amd64","os":"linux"}`)
			for _, blob := range [][]byte{layer, config} {
				var pushed registryDigest
				out := runImage(t, runner, transport, imageCommand("image blob push", credential,
					"blob", "push", repo, "--file", writeTemp(t, dir, "blob", blob), "--output", "json"))
				require.NoError(t, json.Unmarshal([]byte(out), &pushed), "[%s] blob push output: %s", transport, out)
				require.Equal(t, sha256Digest(blob), pushed.Digest, "[%s] blob digest", transport)
			}

			manifest := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,`+
				`"config":{"mediaType":%q,"digest":%q,"size":%d},`+
				`"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
				ociManifestMediaType, ociConfigMediaType, sha256Digest(config), len(config),
				ociLayerMediaType, sha256Digest(layer), len(layer)))
			manifestDigest := sha256Digest(manifest)
			var put registryDigest
			out := runImage(t, runner, transport, imageCommand("image manifest put", credential,
				"manifest", "put", repo, "v1", "--file", writeTemp(t, dir, "manifest.json", manifest),
				"--media-type", ociManifestMediaType, "--output", "json"))
			require.NoError(t, json.Unmarshal([]byte(out), &put), "[%s] manifest put output: %s", transport, out)
			require.Equal(t, manifestDigest, put.Digest, "[%s] manifest digest", transport)

			layerOut := filepath.Join(dir, "layer.out")
			runImage(t, runner, transport, imageCommand("image blob pull", credential,
				"blob", "pull", repo, sha256Digest(layer), "--out", layerOut))
			got, err := os.ReadFile(layerOut)
			require.NoError(t, err)
			assert.Equal(t, layer, got, "[%s] the pulled layer is the pushed bytes", transport)

			manifestOut := filepath.Join(dir, "manifest.out")
			runImage(t, runner, transport, imageCommand("image manifest get", credential,
				"manifest", "get", repo, "v1", "--out", manifestOut, "--output", "json"))
			got, err = os.ReadFile(manifestOut)
			require.NoError(t, err)
			assert.Equal(t, manifest, got, "[%s] the pulled manifest is the pushed bytes", transport)

			out = runImage(t, runner, transport, imageCommand("image tags", credential, "tags", repo, "--output", "json"))
			var tags []string
			require.NoError(t, json.Unmarshal([]byte(out), &tags), "[%s] tags output: %s", transport, out)
			assert.Equal(t, []string{"v1"}, tags, "[%s] tags", transport)

			// A workload of another tenant is refused this tenant's
			// repository: it can neither pull from it nor re-point its tag.
			stdout, stderr, err := runner.Run(imageCommand("image blob pull (other tenant)", intruder,
				"blob", "pull", repo, sha256Digest(layer), "--out", filepath.Join(dir, "intruder.out")))
			require.Error(t, err, "[%s] another tenant's workload pulled the layer: %s", transport, stdout)
			assert.Contains(t, stderr, "403", "[%s] want 403 for another tenant's pull", transport)
			stdout, stderr, err = runner.Run(imageCommand("image manifest put (other tenant)", intruder,
				"manifest", "put", repo, "v1", "--file", writeTemp(t, dir, "intruder.json", manifest),
				"--media-type", ociManifestMediaType, "--output", "json"))
			require.Error(t, err, "[%s] another tenant's workload re-pointed the tag: %s", transport, stdout)
			assert.Contains(t, stderr, "403", "[%s] want 403 for another tenant's push", transport)

			emptyConfig := []byte("{}")
			runImage(t, runner, transport, imageCommand("image blob push (sbom config)", credential,
				"blob", "push", repo, "--file", writeTemp(t, dir, "empty", emptyConfig), "--output", "json"))
			sbom := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"artifactType":%q,`+
				`"config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":%q,"size":%d},`+
				`"layers":[],"subject":{"mediaType":%q,"digest":%q,"size":%d}}`,
				ociManifestMediaType, sbomArtifactType, sha256Digest(emptyConfig), len(emptyConfig),
				ociManifestMediaType, manifestDigest, len(manifest)))
			sbomDigest := sha256Digest(sbom)
			out = runImage(t, runner, transport, imageCommand("image manifest put (sbom)", credential,
				"manifest", "put", repo, sbomDigest, "--file", writeTemp(t, dir, "sbom.json", sbom),
				"--media-type", ociManifestMediaType, "--output", "json"))
			require.NoError(t, json.Unmarshal([]byte(out), &put), "[%s] sbom put output: %s", transport, out)
			assert.Equal(t, manifestDigest, put.Subject, "[%s] the registry reports the sbom's subject", transport)

			var referrers registryReferrers
			out = runImage(t, runner, transport, imageCommand("image referrers", credential,
				"referrers", repo, manifestDigest, "--output", "json"))
			require.NoError(t, json.Unmarshal([]byte(out), &referrers), "[%s] referrers output: %s", transport, out)
			require.Len(t, referrers.Descriptors, 1, "[%s] referrers of the image", transport)
			assert.Equal(t, sbomDigest, referrers.Descriptors[0].Digest, "[%s]", transport)
			assert.Equal(t, sbomArtifactType, referrers.Descriptors[0].ArtifactType, "[%s]", transport)
			assert.False(t, referrers.FiltersApplied, "[%s] no filter was asked for", transport)

			out = runImage(t, runner, transport, imageCommand("image referrers (filtered)", credential,
				"referrers", repo, manifestDigest, "--artifact-type", "application/vnd.example.other", "--output", "json"))
			referrers = registryReferrers{}
			require.NoError(t, json.Unmarshal([]byte(out), &referrers), "[%s] filtered referrers output: %s", transport, out)
			assert.Empty(t, referrers.Descriptors, "[%s] no referrer has the other artifact type", transport)
			assert.True(t, referrers.FiltersApplied, "[%s] the registry applied the filter", transport)
		})
	}
}

// TestOCIRegistry_RequireEncryptedLayers drives a node whose registry has
// oci_registry.require_encrypted_layers set with the CLI on every transport
// that carries /v2: a manifest listing a plain layer is refused with
// MANIFEST_INVALID and is not served, and a manifest whose layer is in the
// ocicrypt encrypted-layer format is stored.
func TestOCIRegistry_RequireEncryptedLayers(t *testing.T) {
	d := startRegistryDaemonWith(t, "require_encrypted_layers: true")
	credential := workloadCredential(t, "pusher")

	for _, transport := range registryTransports {
		t.Run(string(transport), func(t *testing.T) {
			runner := cli.NewTestRunner(t, transport, d.address(transport))
			dir := t.TempDir()
			repo := registryTenant + "/" + cli.UniqueKey(string(transport))

			layer := []byte("ocicrypt ciphertext for " + repo)
			config := []byte(`{"architecture":"amd64","os":"linux"}`)
			for _, blob := range [][]byte{layer, config} {
				runImage(t, runner, transport, imageCommand("image blob push", credential,
					"blob", "push", repo, "--file", writeTemp(t, dir, "blob", blob), "--output", "json"))
			}
			manifest := func(layerType string) string {
				return writeTemp(t, dir, "manifest.json", []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,`+
					`"config":{"mediaType":%q,"digest":%q,"size":%d},`+
					`"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
					ociManifestMediaType, ociConfigMediaType, sha256Digest(config), len(config),
					layerType, sha256Digest(layer), len(layer))))
			}

			stdout, stderr, err := runner.Run(imageCommand("image manifest put (plain layer)", credential,
				"manifest", "put", repo, "plain", "--file", manifest(ociLayerMediaType),
				"--media-type", ociManifestMediaType, "--output", "json"))
			require.Error(t, err, "[%s] a manifest listing a plain layer was stored: %s", transport, stdout)
			assert.Contains(t, stderr, "MANIFEST_INVALID", "[%s] want MANIFEST_INVALID for a plain layer", transport)

			_, _, err = runner.Run(imageCommand("image manifest get (refused)", credential,
				"manifest", "get", repo, "plain", "--out", filepath.Join(dir, "refused.out")))
			require.Error(t, err, "[%s] the refused manifest is served", transport)

			runImage(t, runner, transport, imageCommand("image manifest put (encrypted layer)", credential,
				"manifest", "put", repo, "enc", "--file", manifest(ociLayerMediaType+"+encrypted"),
				"--media-type", ociManifestMediaType, "--output", "json"))
		})
	}
}

// TestOCIRegistry_DefaultNodeRequiresIdentityAndAttestation checks the
// package daemon, which runs the registry's defaults, on every transport
// that carries /v2: a caller with no workload identity (the system admin's
// user certificate is not one) is refused with 401, and a verified workload
// identity without TPM attestation is refused with 403, because attestation
// is required by default. MCP has no registry path and says so.
func TestOCIRegistry_DefaultNodeRequiresIdentityAndAttestation(t *testing.T) {
	configs := requireEveryTransportServed(t)
	credential := workloadCredential(t, "unattested")

	for _, transport := range registryTransports {
		t.Run(string(transport), func(t *testing.T) {
			runner := cli.NewTestRunner(t, transport, configs[transport].Address)

			stdout, stderr, err := runner.Run(imageCommand("image catalog (no workload identity)", nil, "catalog"))
			require.Error(t, err, "[%s] a caller without a workload identity was served: %s", transport, stdout)
			assert.Contains(t, stderr, "401", "[%s] want 401 without a workload identity", transport)

			stdout, stderr, err = runner.Run(imageCommand("image tags (unattested workload)", credential, "tags", registryTenant+"/unattested"))
			require.Error(t, err, "[%s] an unattested workload was served: %s", transport, stdout)
			assert.Contains(t, stderr, "403", "[%s] want 403 for an unattested workload", transport)
		})
	}

	t.Run(string(cli.TransportMCP), func(t *testing.T) {
		runner := cli.NewTestRunner(t, cli.TransportMCP, configs[cli.TransportMCP].Address)
		_, stderr, err := runner.Run(imageCommand("image catalog (mcp)", credential, "catalog"))
		require.Error(t, err, "[mcp] the registry has no MCP path")
		assert.True(t, strings.Contains(stderr, "MCP"), "[mcp] stderr names the unsupported transport: %s", stderr)
	})
}
