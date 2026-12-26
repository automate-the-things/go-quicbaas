package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/bodysecret"
)

// BarrierClient serves the qrdb barrier verbs over the SDK's own REST
// transport, so every barrier request carries the headers the transport was
// built with, the platform bearer set by WithAuthToken among them
// (go-quicbaas#2538). go-qrdb's REST sub-client has no way to add an
// Authorization header, so over REST it reached the server's default-deny
// gate anonymously and was refused with 401.
//
// Each method keeps the HTTP method, path, request body and response type
// of the matching method in go-qrdb sdk/go transport/rest
// (transport_barrier.go), including the SO PIN resolution of the verbs
// that carry one.
//
// The verbs that carry a secret mark their request context with
// withSecretHop, so the transport refuses any redirect hop and any non-https
// hop before the secret is sent: BarrierInitialize, BarrierUnseal,
// BarrierQuorumSubmit, BarrierSeal, BarrierGenerateRecoveryKeys,
// ShareClaimComplete and
// RecoveryShareClaimComplete (whose responses carry a Shamir share).
type BarrierClient struct {
	t *Transport
}

var _ qrdbtransport.BarrierClient = (*BarrierClient)(nil)

// Barrier returns the barrier client bound to this transport.
func (t *Transport) Barrier() *BarrierClient {
	return &BarrierClient{t: t}
}

// bindRequestSOPIN resolves the SO PIN a call carries (its request's own
// SOPin field, or the PIN bound by WithSOPIN) and, when the PIN came from the
// request field alone, binds it to the returned context with WithSOPIN. The
// transport's SOPINRoundTripper then guards every hop of the call, so a
// request-field PIN is refused over http:// and across a redirect to a plain
// or foreign host exactly as a bound one is. The caller defers release.
func bindRequestSOPIN(ctx context.Context, method string, requestPIN qrdbtransport.Secret) (context.Context, qrdbtransport.Secret, func(), error) {
	noop := func() {}
	pin, err := qrdbtransport.ResolveSOPIN(ctx, method, requestPIN)
	if err != nil || len(pin) == 0 {
		return ctx, pin, noop, err
	}
	boundPIN, bound, err := qrdbtransport.SOPINFromContext(ctx)
	clear(boundPIN)
	if err != nil {
		return ctx, nil, noop, err
	}
	if bound {
		return ctx, pin, noop, nil
	}
	boundCtx, release, err := qrdbtransport.WithSOPIN(ctx, pin)
	if err != nil {
		return ctx, nil, noop, err
	}
	return boundCtx, pin, release, nil
}

// doJSONResult sends the barrier request of verb (go-qrdb's method name)
// and, when result is non-nil, decodes the response into it. A status of
// 400 or more comes back as a *qrdbtransport.RequestError carrying verb,
// the status and the SDK's error, as go-qrdb's REST sub-client returned.
// Unlike Transport.doJSONRequest, which
// leaves result untouched on an empty body, it refuses an empty response:
// a zero value (a BarrierStatusResponse with Sealed=false, an empty officer
// list) would report a state the server never sent (go-quicbaas#2538).
func (b *BarrierClient) doJSONResult(ctx context.Context, verb, method, path string, reqBody, result any) error {
	var body []byte
	if reqBody != nil {
		data, err := json.Marshal(reqBody)
		if err != nil {
			return errors.Wrap(err, errors.CodeInvalidInput, "rest.BarrierClient",
				"failed to encode request body")
		}
		body = data
	}

	resp, err := b.t.doRawRequestAnyStatus(ctx, method, path, body, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return b.serverError(verb, resp)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		// A barrier verb answers 200 or 204. Anything else (a 3xx the
		// client did not follow, a 1xx/2xx the server never sends) must
		// not read as success: a seal that was redirected did not seal.
		return errors.New(errors.CodeInternal, "rest.BarrierClient",
			verb+": unexpected HTTP status "+strconv.Itoa(resp.StatusCode)+" from "+path)
	}
	if result == nil {
		return nil
	}
	if len(resp.Body) == 0 {
		return errors.New(errors.CodeInternal, "rest.BarrierClient",
			"empty response from "+path)
	}
	if err := json.Unmarshal(resp.Body, result); err != nil {
		return errors.Wrap(err, errors.CodeInternal, "rest.BarrierClient",
			"failed to decode response")
	}
	return nil
}

// serverError turns a barrier response of 400 or more into the same shape
// tenantServerError returns: a QBError carrying the SDK code, wrapping a
// RequestError that keeps the verb and HTTP status (the CLI prints
// "status 401: ..."). A 501 stays the capability refusal every other
// transport returns, classified CodeUnimplemented.
func (b *BarrierClient) serverError(verb string, resp *rawResponse) error {
	status := resp.StatusCode
	sdkErr := b.t.parseErrorResponse(status, resp.Body)
	msg := sdkErr.Error()
	code := b.t.statusCodeToErrorCode(status)
	if qbErr, ok := sdkErr.(*errors.QBError); ok {
		msg = qbErr.Message
		code = qbErr.Code
	}
	var inner error = sdkErr
	if status == http.StatusNotImplemented {
		inner = &qrdbtransport.CapabilityUnsupportedError{Message: msg}
		code = errors.CodeUnimplemented
	}
	return errors.Wrap(&qrdbtransport.RequestError{Method: verb, StatusCode: status, Err: inner},
		code, "rest.BarrierClient", verb+": "+msg)
}

// doJSONResult sends a JSON request through t and decodes the response into
// result, refusing an empty body. component names the caller in the errors
// it returns.
func doJSONResult(ctx context.Context, t *Transport, component, method, path string, reqBody, result any) error {
	var body []byte
	if reqBody != nil {
		data, err := json.Marshal(reqBody)
		if err != nil {
			return errors.Wrap(err, errors.CodeInvalidInput, component,
				"failed to encode request body")
		}
		body = data
	}

	resp, err := t.doRawRequest(ctx, method, path, body, nil)
	if err != nil {
		return err
	}
	if len(resp.Body) == 0 {
		return errors.New(errors.CodeInternal, component,
			"empty response from "+path)
	}
	if err := json.Unmarshal(resp.Body, result); err != nil {
		return errors.Wrap(err, errors.CodeInternal, component,
			"failed to decode response")
	}
	return nil
}

// officersWireResponse is the REST wire shape of the officer listings.
type officersWireResponse struct {
	Officers []*qrdbtransport.OfficerStatus `json:"officers"`
}

// BarrierInitialize maps to POST /v1/barrier/initialize.
func (b *BarrierClient) BarrierInitialize(ctx context.Context, req *qrdbtransport.BarrierInitializeRequest) error {
	ctx = withSecretHop(ctx, "BarrierInitialize")
	ctx, soPIN, release, err := bindRequestSOPIN(ctx, "BarrierInitialize", req.SOPin)
	if err != nil {
		return err
	}
	defer release()
	body := *req
	body.SOPin = soPIN
	return b.doJSONResult(ctx, "BarrierInitialize", http.MethodPost, "/v1/barrier/initialize", &body, nil)
}

// BarrierUnseal maps to POST /v1/barrier/unseal.
func (b *BarrierClient) BarrierUnseal(ctx context.Context, req *qrdbtransport.BarrierUnsealRequest) error {
	ctx = withSecretHop(ctx, "BarrierUnseal")
	return b.doJSONResult(ctx, "BarrierUnseal", http.MethodPost, "/v1/barrier/unseal", req, nil)
}

// BarrierSeal maps to POST /v1/barrier/seal. The SO PIN, when one is
// configured, comes from the PIN bound by qrdbtransport.WithSOPIN.
func (b *BarrierClient) BarrierSeal(ctx context.Context) error {
	ctx = withSecretHop(ctx, "BarrierSeal")
	soPIN, err := qrdbtransport.ResolveSOPIN(ctx, "BarrierSeal", nil)
	if err != nil {
		return err
	}
	defer soPIN.Wipe()
	var body any
	if len(soPIN) != 0 {
		body = map[string]qrdbtransport.Secret{"so_pin": soPIN}
	}
	return b.doJSONResult(ctx, "BarrierSeal", http.MethodPost, "/v1/barrier/seal", body, nil)
}

// BarrierStatus maps to GET /v1/barrier/status.
func (b *BarrierClient) BarrierStatus(ctx context.Context) (*qrdbtransport.BarrierStatusResponse, error) {
	var resp qrdbtransport.BarrierStatusResponse
	if err := b.doJSONResult(ctx, "BarrierStatus", http.MethodGet, "/v1/barrier/status", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// BarrierInitializeShamir is removed (#1830):
// go-quicbaas serves no system init-shamir route, so the call fails with
// CodeUnimplemented before any request is built or sent. The method stays
// only because go-qrdb's transport.BarrierClient still declares it; a
// Shamir barrier is brought up by the M-of-N ceremony.
func (b *BarrierClient) BarrierInitializeShamir(context.Context, *qrdbtransport.BarrierInitializeShamirRequest) (*qrdbtransport.BarrierInitializeShamirResponse, error) {
	return nil, errors.New(errors.CodeUnimplemented, "rest.BarrierInitializeShamir",
		"go-quicbaas serves no system init-shamir verb (#1830); initialise a Shamir barrier through the ceremony")
}

// BarrierQuorumBegin maps to POST /v1/barrier/quorum/begin: it asks for the
// one-use factor challenge a holder answers in BarrierQuorumSubmit.
func (b *BarrierClient) BarrierQuorumBegin(ctx context.Context, req *qrdbtransport.QuorumBeginRequest) (*qrdbtransport.QuorumChallenge, error) {
	var resp qrdbtransport.QuorumChallenge
	if err := b.doJSONResult(ctx, "QuorumBegin", http.MethodPost, "/v1/barrier/quorum/begin", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// BarrierQuorumSubmit submits one holder's share with the factor response to
// the challenge BarrierQuorumBegin issued. It is how a sealed node unseals
// (op "unseal"), and how a root token is generated (op "root-token").
func (b *BarrierClient) BarrierQuorumSubmit(ctx context.Context, req *qrdbtransport.QuorumSubmitRequest) (*qrdbtransport.QuorumOutcome, error) {
	ctx = withSecretHop(ctx, "BarrierQuorumSubmit")
	var resp qrdbtransport.QuorumOutcome
	if err := b.doJSONResult(ctx, "QuorumSubmit", http.MethodPost, "/v1/barrier/quorum/submit", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// BarrierEnableEncryption maps to POST /v1/barrier/enable-encryption.
func (b *BarrierClient) BarrierEnableEncryption(ctx context.Context, req *qrdbtransport.BarrierEnableEncryptionRequest) (*qrdbtransport.BarrierEnableEncryptionResponse, error) {
	ctx = bodysecret.With(ctx)
	var resp qrdbtransport.BarrierEnableEncryptionResponse
	if err := b.doJSONResult(ctx, "BarrierEnableEncryption", http.MethodPost, "/v1/barrier/enable-encryption", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// BarrierGenerateRecoveryKeys maps to POST /v1/barrier/recovery/generate.
func (b *BarrierClient) BarrierGenerateRecoveryKeys(ctx context.Context, req *qrdbtransport.BarrierGenerateRecoveryKeysRequest) (*qrdbtransport.BarrierRecoveryKeysResponse, error) {
	ctx = withSecretHop(ctx, "BarrierGenerateRecoveryKeys")
	ctx, soPIN, release, err := bindRequestSOPIN(ctx, "BarrierGenerateRecoveryKeys", req.SOPin)
	if err != nil {
		return nil, err
	}
	defer release()
	body := *req
	body.SOPin = soPIN

	var resp qrdbtransport.BarrierRecoveryKeysResponse
	if err := b.doJSONResult(ctx, "BarrierGenerateRecoveryKeys", http.MethodPost, "/v1/barrier/recovery/generate", &body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// BarrierDeleteRecoveryKeys maps to DELETE /v1/barrier/recovery.
func (b *BarrierClient) BarrierDeleteRecoveryKeys(ctx context.Context) error {
	return b.doJSONResult(ctx, "BarrierDeleteRecoveryKeys", http.MethodDelete, "/v1/barrier/recovery", nil, nil)
}

// BarrierHasRecoveryKeys maps to GET /v1/barrier/recovery/status.
func (b *BarrierClient) BarrierHasRecoveryKeys(ctx context.Context) (*qrdbtransport.BarrierHasRecoveryKeysResponse, error) {
	var resp qrdbtransport.BarrierHasRecoveryKeysResponse
	if err := b.doJSONResult(ctx, "BarrierHasRecoveryKeys", http.MethodGet, "/v1/barrier/recovery/status", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// OfficerRegister maps to POST /v1/barrier/officers.
func (b *BarrierClient) OfficerRegister(ctx context.Context, req *qrdbtransport.OfficerRegisterRequest) (*qrdbtransport.OfficerRegisterResponse, error) {
	return b.registerOfficer(ctx, "OfficerRegister", "/v1/barrier/officers", req)
}

// OfficerList maps to GET /v1/barrier/officers.
func (b *BarrierClient) OfficerList(ctx context.Context) ([]*qrdbtransport.OfficerStatus, error) {
	return b.listOfficers(ctx, "OfficerList", "/v1/barrier/officers")
}

// ShareClaimBegin maps to POST /v1/barrier/officers/{username}/claim/begin.
func (b *BarrierClient) ShareClaimBegin(ctx context.Context, req *qrdbtransport.ShareClaimBeginRequest) (*qrdbtransport.ShareClaimBeginResponse, error) {
	return b.claimBegin(ctx, "ShareClaimBegin", "/v1/barrier/officers/"+req.Username+"/claim/begin", req)
}

// ShareClaimComplete maps to POST /v1/barrier/officers/{username}/claim/complete.
func (b *BarrierClient) ShareClaimComplete(ctx context.Context, req *qrdbtransport.ShareClaimCompleteRequest) (*qrdbtransport.ShareClaimCompleteResponse, error) {
	ctx = withSecretHop(ctx, "ShareClaimComplete")
	return b.claimComplete(ctx, "ShareClaimComplete", "/v1/barrier/officers/"+req.Username+"/claim/complete", req)
}

// RecoveryOfficerRegister maps to POST /v1/barrier/recovery/officers.
func (b *BarrierClient) RecoveryOfficerRegister(ctx context.Context, req *qrdbtransport.OfficerRegisterRequest) (*qrdbtransport.OfficerRegisterResponse, error) {
	return b.registerOfficer(ctx, "RecoveryOfficerRegister", "/v1/barrier/recovery/officers", req)
}

// RecoveryShareClaimBegin maps to
// POST /v1/barrier/recovery/officers/{username}/claim/begin.
func (b *BarrierClient) RecoveryShareClaimBegin(ctx context.Context, req *qrdbtransport.ShareClaimBeginRequest) (*qrdbtransport.ShareClaimBeginResponse, error) {
	return b.claimBegin(ctx, "RecoveryShareClaimBegin", "/v1/barrier/recovery/officers/"+req.Username+"/claim/begin", req)
}

// RecoveryShareClaimComplete maps to
// POST /v1/barrier/recovery/officers/{username}/claim/complete.
func (b *BarrierClient) RecoveryShareClaimComplete(ctx context.Context, req *qrdbtransport.ShareClaimCompleteRequest) (*qrdbtransport.ShareClaimCompleteResponse, error) {
	ctx = withSecretHop(ctx, "RecoveryShareClaimComplete")
	return b.claimComplete(ctx, "RecoveryShareClaimComplete", "/v1/barrier/recovery/officers/"+req.Username+"/claim/complete", req)
}

func (b *BarrierClient) registerOfficer(ctx context.Context, verb, path string, req *qrdbtransport.OfficerRegisterRequest) (*qrdbtransport.OfficerRegisterResponse, error) {
	var resp qrdbtransport.OfficerRegisterResponse
	if err := b.doJSONResult(ctx, verb, http.MethodPost, path, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (b *BarrierClient) listOfficers(ctx context.Context, verb, path string) ([]*qrdbtransport.OfficerStatus, error) {
	var wire officersWireResponse
	if err := b.doJSONResult(ctx, verb, http.MethodGet, path, nil, &wire); err != nil {
		return nil, err
	}
	return wire.Officers, nil
}

func (b *BarrierClient) claimBegin(ctx context.Context, verb, path string, req *qrdbtransport.ShareClaimBeginRequest) (*qrdbtransport.ShareClaimBeginResponse, error) {
	var resp qrdbtransport.ShareClaimBeginResponse
	if err := b.doJSONResult(ctx, verb, http.MethodPost, path, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (b *BarrierClient) claimComplete(ctx context.Context, verb, path string, req *qrdbtransport.ShareClaimCompleteRequest) (*qrdbtransport.ShareClaimCompleteResponse, error) {
	var resp qrdbtransport.ShareClaimCompleteResponse
	if err := b.doJSONResult(ctx, verb, http.MethodPost, path, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
