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

package sdlc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/qrdbnode"
)

type staticRoutes struct {
	tenants map[string]string
}

func (r *staticRoutes) Tenant(_ context.Context, projectID string) (string, error) {
	if tenant, ok := r.tenants[projectID]; ok {
		return tenant, nil
	}
	return "", &NotFoundError{Entity: webhookRouteEntity, ID: projectID}
}

type staticSecrets struct {
	secrets map[string][]byte
	err     error

	// issued holds every buffer handed out, so a test can see what the
	// ingestor left in it once it was done.
	issued [][]byte
}

func (s *staticSecrets) WebhookSecret(_ context.Context, _, ref string) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	secret := append([]byte(nil), s.secrets[ref]...)
	s.issued = append(s.issued, secret)
	return secret, nil
}

type webhookRig struct {
	ingestor *WebhookIngestor
	forge    *fakeForge
	nudger   *fakeNudger
	secrets  *staticSecrets
	store    *Store
	reviews  *fakeReviewTrigger
}

func newWebhookRig(t *testing.T) *webhookRig {
	t.Helper()
	store := newTestStore(t)
	if _, err := store.PutBinding(context.Background(), testTenant, testBinding()); err != nil {
		t.Fatal(err)
	}
	forge := newFakeForge()
	nudger := &fakeNudger{}
	secrets := &staticSecrets{secrets: map[string][]byte{"wh": []byte("s3cret")}}
	reviews := &fakeReviewTrigger{}
	ingestor, err := NewWebhookIngestor(&staticRoutes{tenants: map[string]string{testProject: testTenant}}, store, secrets, &fakeForges{forge: forge}, nudger, reviews)
	if err != nil {
		t.Fatal(err)
	}
	return &webhookRig{ingestor: ingestor, forge: forge, nudger: nudger, secrets: secrets, store: store, reviews: reviews}
}

func delivery() WebhookDelivery {
	return WebhookDelivery{ProjectID: testProject, EventType: "issues", DeliveryID: "d1", Signature: "sig", Payload: []byte(`{"action":"opened"}`)}
}

func TestWebhookIngest_VerifiedDeliveryNudgesTheProject(t *testing.T) {
	rig := newWebhookRig(t)
	result, err := rig.ingestor.Ingest(context.Background(), delivery())
	if err != nil || !result.Nudged || result.TenantID != testTenant || result.ProjectID != testProject || result.Event.Kind != EventIssueOpened {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if len(rig.nudger.nudges) != 1 || rig.nudger.nudges[0] != testTenant+"/"+testProject {
		t.Fatalf("nudges = %v", rig.nudger.nudges)
	}
	rig.forge.parseEvent = &ForgeEvent{Kind: EventUnsupported}
	result, err = rig.ingestor.Ingest(context.Background(), delivery())
	if err != nil || result.Nudged || len(rig.nudger.nudges) != 1 {
		t.Fatalf("unsupported event nudged: %+v %v", result, err)
	}
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestOpened, Repo: RepoRef{Owner: "ACME", Repo: "API"}}
	if result, err := rig.ingestor.Ingest(context.Background(), delivery()); err != nil || !result.Nudged {
		t.Fatalf("case-different repository refused: %+v %v", result, err)
	}
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestOpened, Repo: RepoRef{}}
	if result, err := rig.ingestor.Ingest(context.Background(), delivery()); err != nil || !result.Nudged {
		t.Fatalf("delivery naming no repository refused: %+v %v", result, err)
	}
}

// TestWebhookIngest_WipesTheSecretItWasHanded proves the webhook secret does
// not outlive the delivery it verified: whether the delivery is accepted or
// refused after the secret was read, the buffer the resolver handed out is
// all zeros once Ingest returns.
func TestWebhookIngest_WipesTheSecretItWasHanded(t *testing.T) {
	cases := map[string]func(*webhookRig){
		"accepted": func(*webhookRig) {},
		"refused": func(r *webhookRig) {
			r.forge.verifyErr = &WebhookUnverifiedError{Type: ForgeGitea, Reason: "hmac"}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			rig := newWebhookRig(t)
			mutate(rig)
			_, err := rig.ingestor.Ingest(context.Background(), delivery())
			if name == "accepted" && err != nil {
				t.Fatalf("Ingest: %v", err)
			}
			if len(rig.secrets.issued) != 1 {
				t.Fatalf("secrets issued = %d, want 1", len(rig.secrets.issued))
			}
			secret := rig.secrets.issued[0]
			if len(secret) == 0 {
				t.Fatal("the rig handed out an empty secret, so a wipe proves nothing")
			}
			if !bytes.Equal(secret, make([]byte, len(secret))) {
				t.Fatalf("secret left in memory after Ingest: %q", secret)
			}
		})
	}
}

// nodeWorkMark is the context key the mark of TestWebhookIngest_NodeWork sets.
type nodeWorkMark struct{}

// markedNudger records whether each nudge ran with the mark.
type markedNudger struct{ marked []bool }

// NudgeProject implements ProjectNudger.
func (n *markedNudger) NudgeProject(ctx context.Context, _, _ string) error {
	n.marked = append(n.marked, ctx.Value(nodeWorkMark{}) != nil)
	return nil
}

// TestWebhookIngest_NodeWork proves only a delivery whose signature was
// verified and whose repository is the binding's runs as the node's own work.
func TestWebhookIngest_NodeWork(t *testing.T) {
	cases := map[string]struct {
		mutate func(*webhookRig)
		want   error
	}{
		"proven": {mutate: func(*webhookRig) {}},
		"wrong signature": {func(r *webhookRig) {
			r.forge.verifyErr = &WebhookUnverifiedError{Type: ForgeGitea, Reason: "hmac"}
		}, ErrWebhookUnverified},
		"another repository": {func(r *webhookRig) {
			r.forge.parseEvent = &ForgeEvent{Kind: EventIssueOpened, Repo: RepoRef{Owner: "other", Repo: "repo"}}
		}, ErrWebhookRepoMismatch},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rig := newWebhookRig(t)
			tc.mutate(rig)
			nudger := &markedNudger{}
			rig.ingestor.nudger = nudger
			marks := 0
			rig.ingestor.SetNodeWork(func(ctx context.Context) context.Context {
				marks++
				return context.WithValue(ctx, nodeWorkMark{}, true)
			})
			_, err := rig.ingestor.Ingest(context.Background(), delivery())
			if tc.want != nil {
				if !errors.Is(err, tc.want) || marks != 0 || len(nudger.marked) != 0 {
					t.Fatalf("err = %v, marks = %d, nudges = %v; want %v and neither", err, marks, nudger.marked, tc.want)
				}
				return
			}
			if err != nil || marks != 1 || len(nudger.marked) != 1 || !nudger.marked[0] {
				t.Fatalf("err = %v, marks = %d, nudges = %v; want one marked nudge", err, marks, nudger.marked)
			}
		})
	}
}

func TestWebhookIngest_Refusals(t *testing.T) {
	rig := newWebhookRig(t)
	cases := map[string]struct {
		mutate func(*webhookRig, *WebhookDelivery)
		want   error
	}{
		"unknown project": {func(_ *webhookRig, d *WebhookDelivery) { d.ProjectID = "nope" }, ErrNotFound},
		"empty project":   {func(_ *webhookRig, d *WebhookDelivery) { d.ProjectID = "" }, ErrInvalidInput},
		"empty event":     {func(_ *webhookRig, d *WebhookDelivery) { d.EventType = "" }, ErrInvalidInput},
		"empty body":      {func(_ *webhookRig, d *WebhookDelivery) { d.Payload = nil }, ErrInvalidInput},
		"unsigned":        {func(_ *webhookRig, d *WebhookDelivery) { d.Signature = "" }, ErrInvalidInput},
		"bad signature": {func(r *webhookRig, _ *WebhookDelivery) {
			r.forge.verifyErr = &WebhookUnverifiedError{Type: ForgeGitea, Reason: "hmac"}
		}, ErrWebhookUnverified},
		"empty secret":      {func(r *webhookRig, _ *WebhookDelivery) { r.secrets.secrets["wh"] = nil }, ErrWebhookSecretMissing},
		"secret unreadable": {func(r *webhookRig, _ *WebhookDelivery) { r.secrets.err = errors.New("sealed") }, ErrBackend},
		"repo mismatch": {func(r *webhookRig, _ *WebhookDelivery) {
			r.forge.parseEvent = &ForgeEvent{Kind: EventIssueOpened, Repo: RepoRef{Owner: "other", Repo: "repo"}}
		}, ErrWebhookRepoMismatch},
		"unparseable": {func(r *webhookRig, _ *WebhookDelivery) {
			r.forge.parseErr = &InvalidInputError{Field: "payload", Message: "bad"}
		}, ErrInvalidInput},
		"nudge failed": {func(r *webhookRig, _ *WebhookDelivery) { r.nudger.err = errors.New("poller down") }, ErrBackend},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rig := newWebhookRig(t)
			d := delivery()
			tc.mutate(rig, &d)
			_, err := rig.ingestor.Ingest(context.Background(), d)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if len(rig.nudger.nudges) != 0 {
				t.Fatal("a refused delivery nudged the poller")
			}
		})
	}
	// A binding with no webhook secret cannot verify anything.
	binding := testBinding()
	binding.Forge.WebhookSecretRef = ""
	if _, err := rig.store.PutBinding(context.Background(), testTenant, binding); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.ingestor.Ingest(context.Background(), delivery()); !errors.Is(err, ErrWebhookSecretMissing) {
		t.Fatalf("no secret ref: %v", err)
	}
	nilForge, _ := NewWebhookIngestor(&staticRoutes{tenants: map[string]string{testProject: testTenant}}, rig.store, rig.secrets, &fakeForges{}, rig.nudger, nil)
	binding.Forge.WebhookSecretRef = "wh"
	if _, err := rig.store.PutBinding(context.Background(), testTenant, binding); err != nil {
		t.Fatal(err)
	}
	if _, err := nilForge.Ingest(context.Background(), delivery()); !errors.Is(err, ErrForgeNotRegistered) {
		t.Fatalf("nil forge: %v", err)
	}
}

func TestNewWebhookIngestor_RefusesIncompleteWiring(t *testing.T) {
	store := newTestStore(t)
	routes := &staticRoutes{}
	secrets := &staticSecrets{}
	forges := &fakeForges{}
	nudger := &fakeNudger{}
	// A nil review trigger is a NODE THAT REVIEWS NOTHING, which is a real
	// configuration: the constructor accepts it, and every other
	// collaborator remains required.
	if _, err := NewWebhookIngestor(routes, store, secrets, forges, nudger, nil); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][5]bool{
		"routes": {true, false, false, false, false}, "bindings": {false, true, false, false, false},
		"secrets": {false, false, true, false, false}, "forges": {false, false, false, true, false}, "nudger": {false, false, false, false, true},
	} {
		var r WebhookRouter = routes
		var b BindingReader = store
		var s WebhookSecretResolver = secrets
		var f ForgeResolver = forges
		var n ProjectNudger = nudger
		if args[0] {
			r = nil
		}
		if args[1] {
			b = nil
		}
		if args[2] {
			s = nil
		}
		if args[3] {
			f = nil
		}
		if args[4] {
			n = nil
		}
		if _, err := NewWebhookIngestor(r, b, s, f, n, nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s nil accepted: %v", name, err)
		}
	}
}

func newWebhookHTTP(t *testing.T, rig *webhookRig, maxBody int64) (*WebhookHTTPHandler, *[]error) {
	t.Helper()
	var seen []error
	h, err := NewWebhookHTTPHandler(rig.ingestor, func(r *http.Request) string { return strings.TrimPrefix(r.URL.Path, "/hook/") }, maxBody,
		func(_ *http.Request, err error) { seen = append(seen, err) })
	if err != nil {
		t.Fatal(err)
	}
	return h, &seen
}

func post(h http.Handler, projectID, body, signature string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/hook/"+projectID, strings.NewReader(body))
	req.Header.Set(GiteaEventHeader, "issues")
	req.Header.Set(GiteaDeliveryHeader, "d1")
	if signature != "" {
		req.Header.Set(GiteaSignatureHeader, signature)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWebhookHTTP_AcceptsAndRefuses(t *testing.T) {
	rig := newWebhookRig(t)
	h, seen := newWebhookHTTP(t, rig, 64)
	rec := post(h, testProject, `{"action":"opened"}`, "sig")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("accepted: %d %s", rec.Code, rec.Body.String())
	}
	var accepted webhookAcceptedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || !accepted.Accepted || !accepted.Nudged {
		t.Fatalf("body = %s", rec.Body.String())
	}
	if rec := post(h, testProject, `{"action":"opened"}`, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("unsigned: %d", rec.Code)
	}
	if rec := post(h, "nope", `{"action":"opened"}`, "sig"); rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "nope") {
		t.Fatalf("unknown project must be indistinguishable: %d %s", rec.Code, rec.Body.String())
	}
	rig.forge.verifyErr = &WebhookUnverifiedError{Type: ForgeGitea, Reason: "hmac"}
	if rec := post(h, testProject, `{"action":"opened"}`, "bad"); rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "hmac") {
		t.Fatalf("bad signature: %d %s", rec.Code, rec.Body.String())
	}
	rig.forge.verifyErr = nil
	if rec := post(h, testProject, strings.Repeat("x", 65), "sig"); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large: %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/hook/"+testProject, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("GET: %d", rec.Code)
	}
	if len(*seen) < 3 {
		t.Fatalf("the operator saw %d errors", len(*seen))
	}
}

// TestWebhookHTTP_AcknowledgesAnIgnoredDelivery proves a verified delivery to
// a poll-only project is answered 2xx, so the forge does not retry it, and
// that the body names the mode that ignored it.
func TestWebhookHTTP_AcknowledgesAnIgnoredDelivery(t *testing.T) {
	rig := newWebhookRig(t)
	binding := testBinding()
	binding.Discovery = DiscoveryPoll
	if _, err := rig.store.PutBinding(context.Background(), testTenant, binding); err != nil {
		t.Fatal(err)
	}
	h, seen := newWebhookHTTP(t, rig, 64)

	rec := post(h, testProject, `{"action":"opened"}`, "sig")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ignored delivery: %d %s", rec.Code, rec.Body.String())
	}
	var accepted webhookAcceptedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("body = %s: %v", rec.Body.String(), err)
	}
	if !accepted.Accepted || accepted.Nudged || accepted.Ignored != string(DiscoveryPoll) {
		t.Fatalf("body = %s, want accepted, not nudged, ignored by %s", rec.Body.String(), DiscoveryPoll)
	}
	if len(*seen) != 0 {
		t.Fatalf("an ignored delivery is not an error, yet the operator saw %v", *seen)
	}

	rig.forge.verifyErr = &WebhookUnverifiedError{Type: ForgeGitea, Reason: "hmac"}
	if rec := post(h, testProject, `{"action":"opened"}`, "bad"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a badly signed delivery to a poll-only project: %d", rec.Code)
	}
}

// TestWebhookHTTP_ReportsATriageWakeFailureAndStillAccepts proves the
// handler accepts a delivery whose triage wake failed — the forge must not
// retry it — and hands the failure to the operator's error hook, so an
// outage of webhook-driven triage is logged rather than silent.
func TestWebhookHTTP_ReportsATriageWakeFailureAndStillAccepts(t *testing.T) {
	rig := newWebhookRig(t)
	cause := errors.New("the triage scheduler is unavailable")
	rig.ingestor.SetTriageNudger(&fakeNudger{err: cause})
	h, seen := newWebhookHTTP(t, rig, 64)
	rec := post(h, testProject, `{"action":"opened"}`, "sig")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("a failed triage wake still accepts: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), cause.Error()) {
		t.Fatalf("the forge is not told the internal failure: %s", rec.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("the operator sees the triage failure once, got %d: %v", len(*seen), *seen)
	}
	var wake *TriageWakeError
	if !errors.As((*seen)[0], &wake) || !errors.Is((*seen)[0], cause) {
		t.Fatalf("the operator sees the typed failure, got %T: %v", (*seen)[0], (*seen)[0])
	}

	rig.ingestor.SetTriageNudger(&fakeNudger{})
	*seen = nil
	if rec := post(h, testProject, `{"action":"opened"}`, "sig"); rec.Code != http.StatusAccepted || len(*seen) != 0 {
		t.Fatalf("a healthy wake reports nothing: %d %v", rec.Code, *seen)
	}
}

func TestWebhookRefusal_Mapping(t *testing.T) {
	for err, want := range map[error]int{
		&WebhookUnverifiedError{}:          http.StatusUnauthorized,
		&WebhookSecretMissingError{}:       http.StatusUnauthorized,
		&WebhookRepoMismatchError{}:        http.StatusBadRequest,
		&InvalidInputError{}:               http.StatusBadRequest,
		&NotFoundError{}:                   http.StatusUnauthorized,
		&ForgeNotRegisteredError{}:         http.StatusNotImplemented,
		backendError("x", errors.New("y")): http.StatusBadGateway,
		errors.New("mystery"):              http.StatusInternalServerError,
	} {
		if status, _ := webhookRefusal(err); status != want {
			t.Fatalf("%T → %d, want %d", err, status, want)
		}
	}
	if _, err := NewWebhookHTTPHandler(nil, nil, 1, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("nil ingestor")
	}
	rig := newWebhookRig(t)
	if _, err := NewWebhookHTTPHandler(rig.ingestor, nil, 1, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("nil params")
	}
	if _, err := NewWebhookHTTPHandler(rig.ingestor, func(*http.Request) string { return "" }, 0, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("unbounded body")
	}
}

func TestWebhookRouteIndex_RecordTenantForget(t *testing.T) {
	n := qrdbnode.Shared(t)
	index, err := NewWebhookRouteIndex(n.Transaction, n.KV)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	projectID := "route-" + t.Name()
	if _, err := index.Tenant(ctx, projectID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("absent route: %v", err)
	}
	if err := index.Record(ctx, projectID, testTenant); err != nil {
		t.Fatal(err)
	}
	if err := index.Record(ctx, projectID, testTenant); err != nil {
		t.Fatalf("re-recording the same tenant: %v", err)
	}
	if err := index.Record(ctx, projectID, "tenant-b"); !errors.Is(err, ErrWebhookRouteConflict) {
		t.Fatalf("another tenant's claim: %v", err)
	}
	if tenant, err := index.Tenant(ctx, projectID); err != nil || tenant != testTenant {
		t.Fatalf("Tenant = %q, %v", tenant, err)
	}
	if err := index.Forget(ctx, projectID, "tenant-b"); err != nil {
		t.Fatalf("forget by another tenant must be a no-op: %v", err)
	}
	if tenant, err := index.Tenant(ctx, projectID); err != nil || tenant != testTenant {
		t.Fatalf("route lost to a stranger's forget: %q %v", tenant, err)
	}
	if err := index.Forget(ctx, projectID, testTenant); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Tenant(ctx, projectID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after forget: %v", err)
	}
	if err := index.Forget(ctx, projectID, testTenant); err != nil {
		t.Fatalf("double forget: %v", err)
	}
	if err := index.Record(ctx, projectID, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty tenant: %v", err)
	}
	if err := index.Record(ctx, "a/b", testTenant); !errors.Is(err, ErrInvalidKeySegment) {
		t.Fatalf("bad project id: %v", err)
	}
	if _, err := NewWebhookRouteIndex(nil, n.KV); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("nil transactor")
	}
	// Forgotten above; recorded afresh for tenant-c, then a conflict for
	// tenant-d. The node is shared across the package and across -count
	// runs, so the tenant-c route is forgotten again when the test ends.
	if err := index.Record(ctx, projectID, "tenant-c"); err != nil {
		t.Fatalf("re-record after forget: %v", err)
	}
	t.Cleanup(func() {
		if err := index.Forget(context.Background(), projectID, "tenant-c"); err != nil {
			t.Errorf("cleanup forget: %v", err)
		}
	})
	var conflict *WebhookRouteConflictError
	if err := index.Record(ctx, projectID, "tenant-d"); !errors.As(err, &conflict) || conflict.ProjectID != projectID {
		t.Fatalf("conflict shape: %v", err)
	}
}

// =============================================================================
// Review dispatch
// =============================================================================

func TestWebhookIngest_APullRequestDeliveryAsksForAReviewAndStillNudges(t *testing.T) {
	rig := newWebhookRig(t)
	rig.reviews.started = true
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestOpened, Repo: testRepoRef, PullRequestNumber: 41}

	result, err := rig.ingestor.Ingest(context.Background(), delivery())
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if !result.ReviewStarted {
		t.Fatal("a pull-request delivery started no review")
	}
	if got := rig.reviews.requests(); len(got) != 1 || got[0].PullRequest != 41 {
		t.Fatalf("review requests = %v", got)
	}
	// THE REVIEW IS AN ADDITIONAL CONSEQUENCE, NOT AN ALTERNATIVE. The
	// poller stays the single path an issue becomes a Task through,
	// whatever else a delivery is about.
	if !result.Nudged || len(rig.nudger.nudges) != 1 {
		t.Fatalf("a pull-request delivery skipped the nudge: %+v", result)
	}
}

func TestWebhookIngest_AnIssueDeliveryAsksForNoReview(t *testing.T) {
	rig := newWebhookRig(t)
	rig.reviews.started = true
	result, err := rig.ingestor.Ingest(context.Background(), delivery())
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if result.ReviewStarted || len(rig.reviews.requests()) != 0 {
		t.Fatalf("an issue delivery asked for a review: %+v", result)
	}
}

// TestWebhookIngest_APollOnlyProjectIgnoresTheReviewHalfOfADelivery proves
// the two discovery paths are genuinely independent at the ingestor: a
// project that has said its reviews are found by polling ignores the review
// half of a delivery, and STILL nudges the poller — because the mode selects
// how reviews are discovered, not whether a verified delivery is worth
// anything.
func TestWebhookIngest_APollOnlyProjectIgnoresAVerifiedDelivery(t *testing.T) {
	rig := newWebhookRig(t)
	rig.reviews.started = true
	triage := &fakeNudger{}
	rig.ingestor.SetTriageNudger(triage)
	rulings := &fakeRulings{}
	rig.ingestor.SetRulingReadmitter(rulings)
	binding := testBinding()
	binding.Discovery = DiscoveryPoll
	if _, err := rig.store.PutBinding(context.Background(), testTenant, binding); err != nil {
		t.Fatal(err)
	}

	// Every kind a delivery acts on: the poller nudge, the triage wake, the
	// ruling readmission and the review dispatch.
	for _, event := range []*ForgeEvent{
		{Kind: EventIssueOpened, Repo: testRepoRef, IssueNumber: 7},
		{Kind: EventIssueCommented, Repo: testRepoRef, IssueNumber: 24},
		{Kind: EventCheckRunUpdated, Repo: testRepoRef, PullRequestNumber: 41},
	} {
		rig.forge.parseEvent = event
		result, err := rig.ingestor.Ingest(context.Background(), delivery())
		if err != nil {
			t.Fatalf("Ingest(%s): %v", event.Kind, err)
		}
		if result.Ignored != DiscoveryPoll {
			t.Fatalf("Ingest(%s).Ignored = %q, want %q", event.Kind, string(result.Ignored), DiscoveryPoll)
		}
		if result.Nudged || result.Triaged || result.RulingReadmitted || result.ReviewStarted {
			t.Fatalf("a poll-only project acted on a delivery: %+v", result)
		}
	}
	if len(rig.nudger.nudges) != 0 || len(triage.nudges) != 0 || len(rulings.calls) != 0 || len(rig.reviews.requests()) != 0 {
		t.Fatalf("a poll-only project acted on a delivery: nudges=%v triage=%v rulings=%v reviews=%v",
			rig.nudger.nudges, triage.nudges, rulings.calls, rig.reviews.requests())
	}

	// The mode is asked only once the delivery is proven: a bad signature is
	// refused exactly as it is for any other mode.
	rig.forge.verifyErr = &WebhookUnverifiedError{Type: ForgeGitea, Reason: "hmac"}
	if _, err := rig.ingestor.Ingest(context.Background(), delivery()); !errors.Is(err, ErrWebhookUnverified) {
		t.Fatalf("a badly signed delivery to a poll-only project: err = %v, want ErrWebhookUnverified", err)
	}
}

// TestWebhookIngest_ADeliveryModeActsOnAVerifiedDelivery proves `both` (and
// the empty default) and `webhook` keep acting on a delivery: the poller is
// nudged and triage woken, and nothing is reported ignored.
func TestWebhookIngest_ADeliveryModeActsOnAVerifiedDelivery(t *testing.T) {
	for _, mode := range []DiscoveryMode{"", DiscoveryBoth, DiscoveryWebhook} {
		t.Run(mode.String()+"/"+string(mode), func(t *testing.T) {
			rig := newWebhookRig(t)
			triage := &fakeNudger{}
			rig.ingestor.SetTriageNudger(triage)
			binding := testBinding()
			binding.Discovery = mode
			if _, err := rig.store.PutBinding(context.Background(), testTenant, binding); err != nil {
				t.Fatal(err)
			}
			rig.forge.parseEvent = &ForgeEvent{Kind: EventIssueOpened, Repo: testRepoRef, IssueNumber: 7}

			result, err := rig.ingestor.Ingest(context.Background(), delivery())
			if err != nil {
				t.Fatalf("Ingest: %v", err)
			}
			if result.Ignored != "" {
				t.Fatalf("Ignored = %q for a mode that admits deliveries", string(result.Ignored))
			}
			if !result.Nudged || len(rig.nudger.nudges) != 1 {
				t.Fatalf("the poller was not nudged: %+v nudges=%v", result, rig.nudger.nudges)
			}
			if !result.Triaged || len(triage.nudges) != 1 {
				t.Fatalf("triage was not woken: %+v triage=%v", result, triage.nudges)
			}
		})
	}
}

func TestWebhookIngest_AFailedReviewDispatchIsReported(t *testing.T) {
	// Not swallowed: a delivery that verified and then could not start the
	// review it implies is an outage, and reporting it is how the forge's
	// own delivery log shows the retry.
	rig := newWebhookRig(t)
	rig.reviews.err = errors.New("engine is down")
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41}
	if _, err := rig.ingestor.Ingest(context.Background(), delivery()); err == nil {
		t.Fatal("a failed review dispatch was swallowed")
	}
}

// fakeArmedMerges is an in-memory ArmedMergeRecords.
// Forgetting is compare-and-delete, as the interface requires: only the
// record version given is dropped.
type fakeArmedMerges struct {
	records   map[int]ArmedMerge
	readErr   error
	forgetErr error
	forgotten []int
	// onRead, when set, is told each time a record is read.
	onRead func(number int)
}

func (f *fakeArmedMerges) ArmedMerge(_ context.Context, _, _ string, number int) (ArmedMerge, bool, error) {
	if f.onRead != nil {
		f.onRead(number)
	}
	if f.readErr != nil {
		return ArmedMerge{}, false, f.readErr
	}
	record, ok := f.records[number]
	return record, ok, nil
}

func (f *fakeArmedMerges) ForgetArmedMerge(_ context.Context, _, _ string, record ArmedMerge) error {
	if f.forgetErr != nil {
		return f.forgetErr
	}
	if stored, ok := f.records[record.Number]; !ok || stored != record {
		return nil
	}
	delete(f.records, record.Number)
	f.forgotten = append(f.forgotten, record.Number)
	return nil
}

// seedPull gives the rig's forge an open pull request on head.
func (rig *webhookRig) seedPull(number int, head string) {
	rig.forge.mu.Lock()
	defer rig.forge.mu.Unlock()
	rig.forge.prs[number] = &ForgePullRequest{Number: number, HeadSHA: head, State: "open"}
}

// TestWebhookIngest_APushDisarmsTheFactorysArming proves a push to a pull
// request the factory armed undoes that arming and drops its record, so a
// commit pushed after ArmMerge is never landed unreviewed by a forge whose
// auto-merge outlives the push.
func TestWebhookIngest_APushDisarmsTheFactorysArming(t *testing.T) {
	rig := newWebhookRig(t)
	armed := &fakeArmedMerges{records: map[int]ArmedMerge{41: {Number: 41, Head: "aaa"}}}
	rig.ingestor.SetArmedMergeRecords(armed)
	rig.seedPull(41, "bbb")
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "bbb"}
	result, err := rig.ingestor.Ingest(context.Background(), delivery())
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if got := rig.forge.disarmed; len(got) != 1 || got[0] != 41 || !result.Disarmed || result.DisarmErr != nil {
		t.Fatalf("disarmed = %v, result = %+v; want #41 disarmed by its push", got, result)
	}
	if _, still := armed.records[41]; still {
		t.Fatal("the record of an undone arming was kept")
	}
}

// TestWebhookIngest_APushLeavesArmingTheFactoryDidNotSet proves the disarm
// touches only the factory's own arming: a pull request with no record (an
// auto-merge a person set), a node with no records at all, and a delivery
// that names the armed head itself disarm nothing. A delivery that is not a
// push disarms nothing either.
func TestWebhookIngest_APushLeavesArmingTheFactoryDidNotSet(t *testing.T) {
	ctx := context.Background()
	rig := newWebhookRig(t)

	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "bbb"}
	if _, err := rig.ingestor.Ingest(ctx, delivery()); err != nil {
		t.Fatalf("Ingest with no records: %v", err)
	}

	armed := &fakeArmedMerges{records: map[int]ArmedMerge{41: {Number: 41, Head: "aaa"}}}
	rig.ingestor.SetArmedMergeRecords(armed)
	for _, event := range []*ForgeEvent{
		{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 42, HeadSHA: "bbb"},
		{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "aaa"},
		{Kind: EventPullRequestOpened, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "bbb"},
		{Kind: EventCheckRunUpdated, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "bbb"},
	} {
		rig.forge.parseEvent = event
		result, err := rig.ingestor.Ingest(ctx, delivery())
		if err != nil {
			t.Fatalf("Ingest %+v: %v", event, err)
		}
		if result.Disarmed {
			t.Fatalf("%+v disarmed a merge", event)
		}
	}
	if got := rig.forge.disarmed; len(got) != 0 {
		t.Fatalf("disarmed = %v, want nothing the factory did not arm", got)
	}
	if _, still := armed.records[41]; !still {
		t.Fatal("the factory's record was dropped by a delivery that did not move its head")
	}
}

// TestWebhookIngest_AFailedDisarmDoesNotBlockIngest proves a disarm that
// fails is carried in the result, keeps its record for the poll's retry,
// and does not stop the delivery's review dispatch. A forge that cannot arm,
// or a pull request that is gone, has nothing to undo: the record is
// dropped and nothing is reported.
func TestWebhookIngest_AFailedDisarmDoesNotBlockIngest(t *testing.T) {
	ctx := context.Background()
	rig := newWebhookRig(t)
	armed := &fakeArmedMerges{records: map[int]ArmedMerge{41: {Number: 41, Head: "aaa"}}}
	rig.ingestor.SetArmedMergeRecords(armed)
	rig.seedPull(41, "bbb")
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "bbb"}

	rig.forge.disarmErr = errors.New("FORBIDDEN")
	before := len(rig.reviews.requests())
	result, err := rig.ingestor.Ingest(ctx, delivery())
	if err != nil {
		t.Fatalf("a failed disarm failed the delivery: %v", err)
	}
	if result.DisarmErr == nil || result.Disarmed {
		t.Fatalf("result = %+v, want the disarm failure carried", result)
	}
	if len(rig.reviews.requests()) == before {
		t.Fatal("a push whose disarm failed dispatched no review")
	}
	if _, still := armed.records[41]; !still {
		t.Fatal("the record of a failed disarm was dropped; the poll cannot retry it")
	}

	rig.forge.disarmErr = nil
	armed.readErr = errors.New("store is down")
	if result, err := rig.ingestor.Ingest(ctx, delivery()); err != nil || result.DisarmErr == nil {
		t.Fatalf("Ingest = %+v, %v; want a failed record read carried, not returned", result, err)
	}
	armed.readErr = nil

	for _, cause := range []error{&ForgeUnsupportedError{}, ErrNotFound} {
		armed.records[41] = ArmedMerge{Number: 41, Head: "aaa"}
		rig.forge.disarmErr = cause
		result, err := rig.ingestor.Ingest(ctx, delivery())
		if err != nil || result.DisarmErr != nil {
			t.Fatalf("Ingest with disarm %v = %+v, %v", cause, result, err)
		}
		if _, still := armed.records[41]; still {
			t.Fatalf("disarm %v: the record was kept though nothing is armed", cause)
		}
	}
	rig.forge.disarmErr = nil

	// A head the forge cannot be asked for keeps the record for the poll;
	// a pull request the forge no longer has, or a closed one, is dropped
	// without a disarm call.
	armed.records[41] = ArmedMerge{Number: 41, Head: "aaa"}
	disarms := len(rig.forge.disarmed)
	rig.forge.getPRErrs = []error{errors.New("forge is down")}
	if result, err := rig.ingestor.Ingest(ctx, delivery()); err != nil || result.DisarmErr == nil || result.Disarmed {
		t.Fatalf("Ingest with an unreadable head = %+v, %v; want the read failure carried", result, err)
	}
	if _, still := armed.records[41]; !still || len(rig.forge.disarmed) != disarms {
		t.Fatal("an unreadable head dropped the record or disarmed blind")
	}
	rig.forge.prs[41].State = "closed"
	if result, err := rig.ingestor.Ingest(ctx, delivery()); err != nil || result.DisarmErr != nil || result.Disarmed {
		t.Fatalf("Ingest on a closed pull request = %+v, %v", result, err)
	}
	if _, still := armed.records[41]; still || len(rig.forge.disarmed) != disarms {
		t.Fatal("a closed pull request kept its record or was disarmed")
	}
	armed.records[41] = ArmedMerge{Number: 41, Head: "aaa"}
	delete(rig.forge.prs, 41)
	if result, err := rig.ingestor.Ingest(ctx, delivery()); err != nil || result.DisarmErr != nil || result.Disarmed {
		t.Fatalf("Ingest on a vanished pull request = %+v, %v", result, err)
	}
	if _, still := armed.records[41]; still || len(rig.forge.disarmed) != disarms {
		t.Fatal("a vanished pull request kept its record or was disarmed")
	}
}

// TestWebhookHTTP_ReportsAFailedDisarm proves the handler accepts a push
// whose disarm failed, so the forge does not retry it, and tells the
// operator about the arming still standing.
func TestWebhookHTTP_ReportsAFailedDisarm(t *testing.T) {
	rig := newWebhookRig(t)
	rig.ingestor.SetArmedMergeRecords(&fakeArmedMerges{records: map[int]ArmedMerge{41: {Number: 41, Head: "aaa"}}})
	rig.seedPull(41, "bbb")
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "bbb"}
	disarmFailure := errors.New("FORBIDDEN")
	rig.forge.disarmErr = disarmFailure
	h, seen := newWebhookHTTP(t, rig, 1024)
	if rec := post(h, testProject, `{"action":"synchronize"}`, "sig"); rec.Code != http.StatusAccepted {
		t.Fatalf("a push whose disarm failed was refused: %d %s", rec.Code, rec.Body.String())
	}
	reported := false
	for _, err := range *seen {
		reported = reported || errors.Is(err, disarmFailure)
	}
	if !reported {
		t.Fatalf("the operator saw %v, want the failed disarm", *seen)
	}
}

// TestWebhookIngest_ALatePushLeavesANewerArming proves a push delivered
// after the pull request was re-armed on a newer head does not cancel that
// arming: push A is delivered late, the forge's head and the record are
// both B, and nothing is disarmed or forgotten.
func TestWebhookIngest_ALatePushLeavesANewerArming(t *testing.T) {
	rig := newWebhookRig(t)
	armed := &fakeArmedMerges{records: map[int]ArmedMerge{41: {Number: 41, Head: "bbb"}}}
	rig.ingestor.SetArmedMergeRecords(armed)
	rig.seedPull(41, "bbb")
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "aaa"}
	result, err := rig.ingestor.Ingest(context.Background(), delivery())
	if err != nil || result.Disarmed || result.DisarmErr != nil {
		t.Fatalf("Ingest = %+v, %v; want the late push to leave #41 armed", result, err)
	}
	if got := rig.forge.disarmed; len(got) != 0 {
		t.Fatalf("disarmed = %v; a late push cancelled the arming of a newer head", got)
	}
	if record, still := armed.records[41]; !still || record.Head != "bbb" {
		t.Fatalf("record = %+v, %v; want the arming on bbb kept", record, still)
	}
}

// TestWebhookIngest_DisarmWaitsForReArming proves the disarm holds the
// arming lock the arm pass holds: while the arm pass re-arms #41 on head
// B, a late push for A reads no record, and once the lock is released it
// sees B armed on the forge's current head and leaves it.
func TestWebhookIngest_DisarmWaitsForReArming(t *testing.T) {
	rig := newWebhookRig(t)
	read := make(chan int, 4)
	armed := &fakeArmedMerges{records: map[int]ArmedMerge{41: {Number: 41, Head: "aaa"}}, onRead: func(n int) { read <- n }}
	rig.ingestor.SetArmedMergeRecords(armed)
	rig.seedPull(41, "aaa")
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41, HeadSHA: "zzz"}

	unlock := rig.ingestor.ArmingLocks().Lock(testTenant, testProject, 41)
	type ingested struct {
		result *WebhookIngestResult
		err    error
	}
	done := make(chan ingested, 1)
	go func() {
		result, err := rig.ingestor.Ingest(context.Background(), delivery())
		done <- ingested{result, err}
	}()
	select {
	case <-read:
		unlock()
		t.Fatal("the disarm read the record while the arm pass held the lock")
	case <-time.After(150 * time.Millisecond):
	}
	// The arm pass re-arms on B and writes its record, still under lock.
	rig.seedPull(41, "bbb")
	armed.records[41] = ArmedMerge{Number: 41, Head: "bbb"}
	unlock()

	got := <-done
	if got.err != nil || got.result.Disarmed || got.result.DisarmErr != nil {
		t.Fatalf("Ingest = %+v, %v; want B left armed", got.result, got.err)
	}
	if len(rig.forge.disarmed) != 0 {
		t.Fatalf("disarmed = %v; the disarm cancelled the re-arming", rig.forge.disarmed)
	}
	if record := armed.records[41]; record.Head != "bbb" {
		t.Fatalf("record = %+v; want B's record kept", record)
	}
}

// TestFakeArmedMerges_ForgetsOnlyTheGivenVersion pins the fake to the
// interface's compare-and-delete contract the disarm relies on.
func TestFakeArmedMerges_ForgetsOnlyTheGivenVersion(t *testing.T) {
	armed := &fakeArmedMerges{records: map[int]ArmedMerge{41: {Number: 41, Head: "bbb"}}}
	if err := armed.ForgetArmedMerge(context.Background(), testTenant, testProject, ArmedMerge{Number: 41, Head: "aaa"}); err != nil {
		t.Fatal(err)
	}
	if _, still := armed.records[41]; !still {
		t.Fatal("forgetting head aaa dropped the record re-armed on bbb")
	}
}

// TestMergeArmingLocks_SerializesOnePullRequest proves the lock excludes a
// second holder of the same pull request, admits another pull request at
// once, and is released by its unlock, which is safe to call twice.
func TestMergeArmingLocks_SerializesOnePullRequest(t *testing.T) {
	var locks MergeArmingLocks
	unlock := locks.Lock(testTenant, testProject, 41)
	other := make(chan struct{})
	go func() {
		locks.Lock(testTenant, testProject, 42)()
		close(other)
	}()
	select {
	case <-other:
	case <-time.After(5 * time.Second):
		t.Fatal("another pull request waited on #41's lock")
	}
	second := make(chan struct{})
	go func() {
		locks.Lock(testTenant, testProject, 41)()
		close(second)
	}()
	select {
	case <-second:
		t.Fatal("a second holder took #41's lock while it was held")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	unlock()
	select {
	case <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("#41's lock was not released")
	}
	locks.mu.Lock()
	left := len(locks.slots)
	locks.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d lock slots left after every holder released", left)
	}
}

// TestWebhookIngest_APushDisarmsOnAPollOnlyProject: the disarm is a safety
// step, not discovery, so a delivery that does reach a project whose
// discovery is poll-only still disarms the factory's arming. A project that
// gets no deliveries at all is covered by ReconcileMergeArming on the poll
// and by ArmMerge's stale-approval guard, not by this path.
func TestWebhookIngest_APushDisarmsOnAPollOnlyProject(t *testing.T) {
	rig := newWebhookRig(t)
	binding, err := rig.store.GetBinding(context.Background(), testTenant, testProject)
	if err != nil {
		t.Fatal(err)
	}
	binding.Discovery = DiscoveryPoll
	if _, err := rig.store.PutBinding(context.Background(), testTenant, binding); err != nil {
		t.Fatal(err)
	}
	rig.ingestor.SetArmedMergeRecords(&fakeArmedMerges{records: map[int]ArmedMerge{41: {Number: 41, Head: "aaa"}}})
	rig.seedPull(41, "bbb")
	rig.forge.parseEvent = &ForgeEvent{Kind: EventPullRequestUpdated, Repo: testRepoRef, PullRequestNumber: 41}
	result, err := rig.ingestor.Ingest(context.Background(), delivery())
	if err != nil || result.Ignored != DiscoveryPoll {
		t.Fatalf("Ingest = %+v, %v; want the delivery ignored by a poll-only project", result, err)
	}
	if got := rig.forge.disarmed; len(got) != 1 || got[0] != 41 {
		t.Fatalf("disarmed = %v, want #41 disarmed even on a poll-only project", got)
	}
}
