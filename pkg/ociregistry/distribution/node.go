package distribution

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

// NodeRegistryConfig is what a node supplies to serve the OCI registry at
// /v2: its object-storage service, its pinned SPIFFE trust domain and,
// once go-xkms peergate is pinned, its TPM quote attestor.
type NodeRegistryConfig struct {
	// Logger logs the registry; nil uses slog.Default().
	Logger *slog.Logger
	// Objects is the node's object-storage service. Blobs, manifests,
	// tags and attestation sessions are objects in it.
	Objects ociregistry.ObjectStore
	// TrustDomain is the SPIFFE trust domain a workload identity is
	// pinned to.
	TrustDomain string
	// Attestor verifies TPM quotes. Nil selects an attestor that refuses
	// every quote, so with attestation required (the default) no request
	// is served until a production attestor is supplied.
	Attestor ociregistry.Attestor
	// AllowUnattested serves a verified workload identity without TPM
	// attestation. Off by default: attestation is required.
	AllowUnattested bool
	// RequireEncryptedLayers refuses a manifest that lists a layer whose
	// media type is not an ocicrypt encrypted-layer media type. Off by
	// default.
	RequireEncryptedLayers bool
	// Limits bounds uploads and listings; zero fields take the defaults.
	Limits OCIDistLimits
}

// AttestorUnavailableError is the refusal of the attestor a node uses
// when none is configured.
type AttestorUnavailableError struct{}

func (AttestorUnavailableError) Error() string {
	return "registry: no TPM quote attestor is configured on this node"
}

// unavailableAttestor refuses every quote. It still issues nonces, so the
// challenge route answers and the refusal comes at verification.
type unavailableAttestor struct{}

func (unavailableAttestor) VerifyQuote(context.Context, []byte, []byte, []byte, []byte) (map[int][]byte, error) {
	return nil, AttestorUnavailableError{}
}

func (unavailableAttestor) GenerateNonce(context.Context) ([]byte, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return nonce, nil
}

// VerifiedWorkloadPolicy is the node's registry access policy: a request
// is allowed when it carries a workload identity. The gates admit only a
// SPIFFE workload ID of a verified client certificate in the pinned trust
// domain, and, when attestation is required, only an attested one.
type VerifiedWorkloadPolicy struct{}

// Evaluate allows input whose client_id is a non-empty string.
func (VerifiedWorkloadPolicy) Evaluate(_ context.Context, _ string, input map[string]any) (*ociregistry.PolicyDecision, error) {
	if id, _ := input["client_id"].(string); id != "" {
		return &ociregistry.PolicyDecision{Allow: true}, nil
	}
	return &ociregistry.PolicyDecision{Allow: false, Reason: "no workload identity"}, nil
}

// NewNodeRegistryHandler composes the registry a node serves at /v2: the
// registry over the object-storage service, sessions kept as objects of
// the same service, the workload identity of the verified client
// certificate, and attestation required unless AllowUnattested is set.
// The registry encrypts no layer itself: blobs are protected at rest by
// the object store's tenant DEK.
func NewNodeRegistryHandler(cfg NodeRegistryConfig) (http.Handler, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	client, err := ociregistry.NewObjectStoreClient(cfg.Objects)
	if err != nil {
		return nil, err
	}
	storage, err := ociregistry.NewQuicBaaSStorage(client)
	if err != nil {
		return nil, err
	}
	identity, err := VerifiedWorkloadIdentity(cfg.TrustDomain)
	if err != nil {
		return nil, err
	}
	attestor := cfg.Attestor
	if attestor == nil {
		attestor = unavailableAttestor{}
	}

	regCfg := ociregistry.DefaultRegistryConfig()
	regCfg.TLS.Enabled = false // the node's REST listener terminates TLS
	regCfg.Attestation.RequireAttestation = !cfg.AllowUnattested
	regCfg.RequireEncryptedLayers = cfg.RequireEncryptedLayers
	reg, err := ociregistry.NewRegistry(regCfg, logger, ociregistry.WithStorage(storage), ociregistry.WithAttestor(attestor))
	if err != nil {
		return nil, err
	}

	auth, err := ociregistry.NewRegistryAuthHandler(attestor, VerifiedWorkloadPolicy{}, client)
	if err != nil {
		return nil, err
	}
	att := regCfg.Attestation
	return NewRegistryHandler(RegistryHandlerConfig{
		Logger:      logger,
		Backend:     reg,
		Identity:    identity,
		Auth:        auth,
		Attestation: &att,
		Limits:      cfg.Limits,
	})
}
