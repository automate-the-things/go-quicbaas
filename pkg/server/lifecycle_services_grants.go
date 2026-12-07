package server

import (
	"context"
	"crypto/x509"
	"errors"
	"math/big"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
)

// errServicePlaneGrants is the sentinel a ServicePlaneGrantsError unwraps
// to: a node dependency the deploy grants need is not up yet. The lazy
// resolver retries on the next call, as it does a platform shard that is
// not up.
var errServicePlaneGrants = errors.New("service plane: the node cannot build the deploy grants yet")

// ServicePlaneGrantsError reports the node dependency the deploy grants
// are missing.
type ServicePlaneGrantsError struct {
	Missing string
}

// Error implements error.
func (e *ServicePlaneGrantsError) Error() string {
	return "service plane: the node cannot build the deploy grants: no " + e.Missing
}

// Unwrap returns errServicePlaneGrants.
func (e *ServicePlaneGrantsError) Unwrap() error {
	return errServicePlaneGrants
}

// servicePlaneGrants returns the grants the plane runs. An application
// that supplies its own keeps them; otherwise the node builds the five
// (grants.All) over its go-xkms CA, secrets manager, the platform shard's
// registry and iam.WorkloadRoleBinder over its IAM identity store, with
// names and certificates under rt.Domain (default: the SPIFFE trust domain).
func (s *Server) servicePlaneGrants(ctx context.Context, rt service.ServicePlaneRuntime, client *qrdbsdk.Client) ([]serviceplane.Grant, error) {
	if len(rt.Grants) > 0 {
		return rt.Grants, nil
	}
	// IAM attaches after the plane's recovery loop starts; iamReady is
	// stored after s.iamComponents, so loading it first orders the reads.
	if !s.iamReady.Load() {
		return nil, &ServicePlaneGrantsError{Missing: "IAM identity store"}
	}
	if s.xkmsCA == nil {
		return nil, &ServicePlaneGrantsError{Missing: "certificate authority"}
	}
	if s.secretsManager == nil {
		return nil, &ServicePlaneGrantsError{Missing: "secrets manager"}
	}
	if s.iamComponents == nil || s.iamComponents.GetIdentityStore() == nil {
		return nil, &ServicePlaneGrantsError{Missing: "IAM identity store"}
	}
	store := s.iamComponents.GetIdentityStore()
	reg, err := registry.NewFromClient(ctx, client)
	if err != nil {
		return nil, err
	}
	trustDomain := s.config.IAM.SPIFFETrustDomain
	domain := rt.Domain
	if domain == "" {
		domain = trustDomain
	}
	return grants.All(grants.Config{
		// Resolved per call, so a CA that UpdateCA swaps in after the
		// plane is built issues and revokes the next grant.
		CA:          liveServiceGrantCA{current: s.serviceGrantCA},
		Secrets:     s.secretsManager,
		Registry:    reg,
		Roles:       &iam.WorkloadRoleBinder{Store: store},
		Domain:      domain,
		TrustDomain: trustDomain,
		// Renewed by RenewNames on every recovery tick.
		NameTTL: grants.DefaultNameTTL,
	})
}

// serviceGrantCA is the node's current CA for service grants: the CA
// adapter's (Server.revocationCA, swapped by UpdateCA) once it is wired, else
// s.xkmsCA, which nothing can replace while no adapter is wired (UpdateCA
// refuses until it is).
func (s *Server) serviceGrantCA() xkmssdk.TrustedCA {
	if ca := s.revocationCA(); ca != nil {
		return ca
	}
	if s.caAdapter != nil {
		return nil
	}
	return s.xkmsCA
}

// errServiceGrantNoCA is returned by liveServiceGrantCA when the node has no
// certificate authority at the moment of the call.
var errServiceGrantNoCA = errors.New("service grants: node has no certificate authority")

// liveServiceGrantCA is the grants.CA the service plane signs and revokes
// with. It looks up the node's current CA on every call (Server.revocationCA,
// the locked read of the CA adapter), so a CA replaced by UpdateCA after the
// plane was built is the one the next grant uses, never the one captured at
// build time.
type liveServiceGrantCA struct {
	current func() xkmssdk.TrustedCA
}

func (c liveServiceGrantCA) ca() (xkmssdk.TrustedCA, error) {
	ca := c.current()
	if ca == nil {
		return nil, errServiceGrantNoCA
	}
	return ca, nil
}

// SignCSR signs csrPEM with the node's current CA.
func (c liveServiceGrantCA) SignCSR(ctx context.Context, csrPEM []byte, opts *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error) {
	ca, err := c.ca()
	if err != nil {
		return nil, err
	}
	return ca.SignCSR(ctx, csrPEM, opts)
}

// Revoke revokes serial with the node's current CA.
func (c liveServiceGrantCA) Revoke(ctx context.Context, serial *big.Int, reason int) error {
	ca, err := c.ca()
	if err != nil {
		return err
	}
	return ca.Revoke(ctx, serial, reason)
}
