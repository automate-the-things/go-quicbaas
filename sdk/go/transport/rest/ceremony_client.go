package rest

import (
	"context"
	"net/http"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// CeremonyClient serves the qrdb ceremony verbs over the SDK's own REST
// transport, so every ceremony request carries the headers the transport was
// built with, the platform bearer set by WithAuthToken among them. go-qrdb's
// REST sub-client has no way to add an Authorization header, so over REST
// an operational node's default-deny gate refused it with 401.
//
// Each method keeps the HTTP method, path, request body and response type
// of the matching method in go-qrdb sdk/go transport/rest
// (transport_ceremony.go), including the SO PIN resolution of the verbs
// that carry one.
//
// The verbs that carry a secret mark their request context with
// withSecretHop, so the transport refuses any redirect hop and any non-https
// hop before the secret is sent: CeremonyInitialize and CeremonySignCSR
// (which carry an SO PIN). A custodian's unseal share goes through the
// barrier quorum (BarrierClient.BarrierQuorumBegin and BarrierQuorumSubmit).
type CeremonyClient struct {
	t *Transport
}

var _ qrdbtransport.CeremonyClient = (*CeremonyClient)(nil)

// Ceremony returns the ceremony client bound to this transport.
func (t *Transport) Ceremony() *CeremonyClient {
	return &CeremonyClient{t: t}
}

// doJSONResult sends a ceremony request and decodes the response into
// result, refusing an empty body: a zero CeremonyStatusResponse would
// report a state the server never sent.
func (c *CeremonyClient) doJSONResult(ctx context.Context, method, path string, reqBody, result any) error {
	return doJSONResult(ctx, c.t, "rest.CeremonyClient", method, path, reqBody, result)
}

// CeremonyInitialize starts the initialization ceremony. Maps to
// POST /v1/ceremony/initialize. The SO PIN travels in the request's so_pin
// field, taken from the PIN bound by WithSOPIN when the request has none.
func (c *CeremonyClient) CeremonyInitialize(ctx context.Context, req *qrdbtransport.CeremonyInitializeRequest) (*qrdbtransport.CeremonyInitializeResponse, error) {
	ctx = withSecretHop(ctx, "CeremonyInitialize")
	ctx, soPIN, release, err := bindRequestSOPIN(ctx, "CeremonyInitialize", req.SOPin)
	if err != nil {
		return nil, err
	}
	defer release()
	body := *req
	body.SOPin = soPIN
	var resp qrdbtransport.CeremonyInitializeResponse
	if err := c.doJSONResult(ctx, http.MethodPost, "/v1/ceremony/initialize", &body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CeremonyStatus returns the current ceremony state. Maps to
// GET /v1/ceremony/status.
func (c *CeremonyClient) CeremonyStatus(ctx context.Context) (*qrdbtransport.CeremonyStatusResponse, error) {
	var resp qrdbtransport.CeremonyStatusResponse
	if err := c.doJSONResult(ctx, http.MethodGet, "/v1/ceremony/status", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CeremonySignCSR submits a CSR for signing. Maps to
// POST /v1/ceremony/sign-csr. The SO PIN travels in the request's so_pin
// field, taken from the PIN bound by WithSOPIN when the request has none.
func (c *CeremonyClient) CeremonySignCSR(ctx context.Context, req *qrdbtransport.SignCSRInitRequest) (*qrdbtransport.SignCSRInitResponse, error) {
	ctx = withSecretHop(ctx, "CeremonySignCSR")
	ctx, soPIN, release, err := bindRequestSOPIN(ctx, "CeremonySignCSR", req.SOPin)
	if err != nil {
		return nil, err
	}
	defer release()
	body := *req
	body.SOPin = soPIN
	var resp qrdbtransport.SignCSRInitResponse
	if err := c.doJSONResult(ctx, http.MethodPost, "/v1/ceremony/sign-csr", &body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CeremonyEnrollExternalOfficer enrols an officer whose key material lives
// outside go-qrdb. Maps to POST /v1/init/enroll-external-officer.
func (c *CeremonyClient) CeremonyEnrollExternalOfficer(ctx context.Context, req *qrdbtransport.EnrollExternalOfficerRequest) (*qrdbtransport.EnrollExternalOfficerResponse, error) {
	var resp qrdbtransport.EnrollExternalOfficerResponse
	if err := c.doJSONResult(ctx, http.MethodPost, "/v1/init/enroll-external-officer", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
