package okta

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
	"github.com/jeremyhahn/go-quicbaas/pkg/idp/idptest"
)

type orgApp struct {
	id, label, clientID, status string
}

// oktaOrg is an Okta org that keeps its state: the apps, groups, assignments
// and access policies the Management API created and deleted. It serves its
// app listing pageSize apps at a time.
type oktaOrg struct {
	t        *testing.T
	pageSize int

	mu       sync.Mutex
	seq      int
	apps     []*orgApp
	groups   map[string]string          // ID to name
	assigned map[string]map[string]bool // group ID to app IDs
	policies map[string]string          // ID to name
	writes   []string                   // "METHOD path" of every request but GET
	fail     map[string]int             // "METHOD path" to the status it answers
}

func newOktaOrg(t *testing.T) *oktaOrg {
	return &oktaOrg{
		t: t, pageSize: 2,
		groups: map[string]string{}, assigned: map[string]map[string]bool{}, policies: map[string]string{}, fail: map[string]int{},
	}
}

func (o *oktaOrg) nextID(prefix string) string {
	o.seq++
	return fmt.Sprintf("%s%d", prefix, o.seq)
}

func (o *oktaOrg) addGroup(name string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	id := o.nextID("grp")
	o.groups[id] = name
	return id
}

func (o *oktaOrg) setFail(request string, code int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if code == 0 {
		delete(o.fail, request)
		return
	}
	o.fail[request] = code
}

func (o *oktaOrg) takeWrites() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	w := o.writes
	o.writes = nil
	return w
}

func (o *oktaOrg) app(clientID string) *orgApp {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, a := range o.apps {
		if a.clientID == clientID {
			c := *a
			return &c
		}
	}
	return nil
}

func (o *oktaOrg) groupNames() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	names := make([]string, 0, len(o.groups))
	for _, n := range o.groups {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func (o *oktaOrg) policyNames() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	names := make([]string, 0, len(o.policies))
	for _, n := range o.policies {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func (a *orgApp) json() map[string]any {
	return map[string]any{
		"id": a.id, "label": a.label, "status": a.status,
		"credentials": map[string]any{"oauthClient": map[string]any{"client_id": a.clientID, "client_secret": "secret-" + a.id}},
	}
}

func groupJSON(id, name string) map[string]any {
	return map[string]any{"id": id, "profile": map[string]any{"name": name}}
}

func notFound(w http.ResponseWriter) {
	writeOktaErr(w, http.StatusNotFound, "E0000007", "Not found")
}

func (o *oktaOrg) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	request := r.Method + " " + r.URL.Path
	if r.Method != http.MethodGet {
		o.writes = append(o.writes, request)
	}
	if code, ok := o.fail[request]; ok {
		writeOktaErr(w, code, "E0000009", "injected failure")
		return
	}
	var body struct {
		Name    string `json:"name"`
		Label   string `json:"label"`
		Profile struct {
			Name string `json:"name"`
		} `json:"profile"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body) // a request with no body leaves it empty
	}
	const authz = "/api/v1/authorizationServers/default/"
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
	switch {
	case request == "GET /api/v1/users/me":
		writeJSON(w, http.StatusOK, map[string]any{"id": "owner1"})
	case request == "GET /api/v1/apps":
		o.listApps(w, r)
	case request == "POST /api/v1/apps":
		a := &orgApp{id: o.nextID("app"), label: body.Label, clientID: o.nextID("client"), status: "ACTIVE"}
		o.apps = append(o.apps, a)
		writeJSON(w, http.StatusOK, a.json())
	case parts[0] == "apps":
		o.serveApp(w, r, parts[1:])
	case request == "GET /api/v1/groups":
		out := []any{}
		for id, name := range o.groups {
			if strings.HasPrefix(name, r.URL.Query().Get("q")) {
				out = append(out, groupJSON(id, name))
			}
		}
		writeJSON(w, http.StatusOK, out)
	case request == "POST /api/v1/groups":
		id := o.nextID("grp")
		o.groups[id] = body.Profile.Name
		writeJSON(w, http.StatusOK, groupJSON(id, body.Profile.Name))
	case parts[0] == "groups":
		o.serveGroup(w, r, parts[1:])
	case request == "GET "+authz+"scopes", request == "GET "+authz+"claims":
		writeJSON(w, http.StatusOK, []any{})
	case request == "POST "+authz+"scopes", request == "POST "+authz+"claims":
		writeJSON(w, http.StatusOK, map[string]any{"id": "x1"})
	case request == "GET "+authz+"policies":
		out := []any{}
		for id, name := range o.policies {
			out = append(out, map[string]any{"id": id, "name": name})
		}
		writeJSON(w, http.StatusOK, out)
	case request == "POST "+authz+"policies":
		id := o.nextID("pol")
		o.policies[id] = body.Name
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "name": body.Name})
	case strings.HasSuffix(r.URL.Path, "/rules"):
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, []any{})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": "rule1"})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, authz+"policies/"):
		id := parts[len(parts)-1]
		if _, ok := o.policies[id]; !ok {
			notFound(w)
			return
		}
		delete(o.policies, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		o.t.Errorf("unexpected request %s", request)
		w.WriteHeader(http.StatusNotImplemented)
	}
}

// listApps serves one page of the apps and, as Okta does, a Link header that
// names the next one.
func (o *oktaOrg) listApps(w http.ResponseWriter, r *http.Request) {
	start := 0
	if after := r.URL.Query().Get("after"); after != "" {
		start = 1 + slices.IndexFunc(o.apps, func(a *orgApp) bool { return a.id == after })
	}
	end := min(start+o.pageSize, len(o.apps))
	out := []any{}
	for _, a := range o.apps[start:end] {
		out = append(out, a.json())
	}
	w.Header().Add("Link", `<https://elsewhere.example/api/v1/apps?limit=200>; rel="self"`)
	if end < len(o.apps) {
		w.Header().Add("Link", fmt.Sprintf(`<https://elsewhere.example/api/v1/apps?after=%s&limit=200>; rel="next"`, o.apps[end-1].id))
	}
	writeJSON(w, http.StatusOK, out)
}

func (o *oktaOrg) serveApp(w http.ResponseWriter, r *http.Request, parts []string) {
	i := slices.IndexFunc(o.apps, func(a *orgApp) bool { return a.id == parts[0] })
	if i < 0 {
		notFound(w)
		return
	}
	a := o.apps[i]
	switch {
	case len(parts) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodPut):
		writeJSON(w, http.StatusOK, a.json())
	case len(parts) == 1 && r.Method == http.MethodDelete:
		if a.status != "INACTIVE" { // Okta deletes only an inactive app
			writeOktaErr(w, http.StatusForbidden, "E0000056", "Delete application forbidden.")
			return
		}
		o.apps = slices.Delete(o.apps, i, i+1)
		for _, apps := range o.assigned {
			delete(apps, a.id)
		}
		w.WriteHeader(http.StatusNoContent)
	case len(parts) == 3 && parts[2] == "deactivate" && r.Method == http.MethodPost:
		a.status = "INACTIVE"
		writeJSON(w, http.StatusOK, map[string]any{})
	case len(parts) == 3 && parts[1] == "groups" && r.Method == http.MethodPut:
		if o.assigned[parts[2]] == nil {
			o.assigned[parts[2]] = map[string]bool{}
		}
		o.assigned[parts[2]][a.id] = true
		writeJSON(w, http.StatusOK, map[string]any{})
	default:
		o.t.Errorf("unexpected app request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func (o *oktaOrg) serveGroup(w http.ResponseWriter, r *http.Request, parts []string) {
	id := parts[0]
	if _, ok := o.groups[id]; !ok {
		notFound(w)
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodDelete:
		delete(o.groups, id)
		delete(o.assigned, id)
		w.WriteHeader(http.StatusNoContent)
	case len(parts) == 2 && parts[1] == "apps" && r.Method == http.MethodGet:
		out := []any{}
		for _, a := range o.apps {
			if o.assigned[id][a.id] {
				out = append(out, a.json())
			}
		}
		writeJSON(w, http.StatusOK, out)
	case len(parts) == 2 && parts[1] == "users" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, []any{})
	case len(parts) == 3 && parts[1] == "users" && r.Method == http.MethodPut:
		w.WriteHeader(http.StatusNoContent)
	default:
		o.t.Errorf("unexpected group request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotImplemented)
	}
}

// onboardOrg onboards tenantID in org with its own app label and the groups
// named.
func onboardOrg(t *testing.T, srv *Server, tenantID string, groups ...string) (*idpv1.OnboardTenantResponse, *idpv1.OffboardTenantRequest) {
	t.Helper()
	req := onboardRequest()
	req.TenantId, req.AppLabel, req.Groups, req.SeedAdminGroup = tenantID, "App "+tenantID, nil, ""
	for _, g := range groups {
		req.Groups = append(req.Groups, &idpv1.GroupSpec{Name: g})
	}
	resp, err := srv.OnboardTenant(context.Background(), req)
	if err != nil {
		t.Fatalf("OnboardTenant(%s): %v", tenantID, err)
	}
	return resp, &idpv1.OffboardTenantRequest{
		TenantId: tenantID, Org: req.GetOrg(), ClientId: resp.GetClientId(), Groups: resp.GetGroups(), Credential: req.GetCredential(),
	}
}

func TestServer_PassesContract(t *testing.T) {
	srv, _ := newTestServer(t, &tokenCheckingOkta{want: serverTestToken, next: newOktaOrg(t)})
	// Login is nil: the row's login slice serves VerifyLogin.
	idptest.RunContract(t, idptest.Harness{
		Server: srv, Credential: &idpv1.ProviderCredential{ApiToken: serverTestToken}, Org: "acme",
	})
}

func TestServer_OffboardRemovesAppPolicyAndGroups(t *testing.T) {
	org := newOktaOrg(t)
	okta := &tokenCheckingOkta{want: serverTestToken, next: org}
	srv, ct := newTestServer(t, okta)
	// Enough earlier apps that the tenant's is not on the listing's first page.
	for _, id := range []string{"other1", "other2", "other3"} {
		onboardOrg(t, srv, id, id+" Users")
	}
	on, off := onboardOrg(t, srv, "t1", "T1 Admins", "T1 Users")
	appPath := "/api/v1/apps/" + org.app(on.GetClientId()).id
	org.takeWrites()

	if _, err := srv.OffboardTenant(context.Background(), off); err != nil {
		t.Fatalf("OffboardTenant: %v", err)
	}
	if a := org.app(on.GetClientId()); a != nil {
		t.Errorf("the tenant's app is still in the org: %+v", a)
	}
	if got, want := org.groupNames(), []string{"other1 Users", "other2 Users", "other3 Users"}; !slices.Equal(got, want) {
		t.Errorf("groups left = %v, want %v", got, want)
	}
	wantPolicies := []string{"App other1 Access Policy", "App other2 Access Policy", "App other3 Access Policy"}
	if got := org.policyNames(); !slices.Equal(got, wantPolicies) {
		t.Errorf("policies left = %v, want %v", got, wantPolicies)
	}
	writes := org.takeWrites()
	if len(writes) != 5 || writes[0] != "POST "+appPath+"/lifecycle/deactivate" || writes[len(writes)-1] != "DELETE "+appPath {
		t.Errorf("writes = %v, want the deactivation first, the policy and two groups, and the app's deletion last", writes)
	}
	// The listing's links name another host; every request still went through
	// the host's client to the org.
	if n := len(okta.headers()); n != ct.count() {
		t.Errorf("Okta saw %d requests, the host client carried %d", n, ct.count())
	}
}

func TestServer_OffboardKeepsGroupsItDidNotCreate(t *testing.T) {
	org := newOktaOrg(t)
	org.addGroup("Engineering")
	srv, _ := newTestServer(t, org)
	on, off := onboardOrg(t, srv, "t1", "Engineering", "T1 Users")
	if g := on.GetGroups(); !g[0].GetExisted() || g[1].GetExisted() {
		t.Fatalf("onboarded groups = %v, want only Engineering marked existed", g)
	}
	if _, err := srv.OffboardTenant(context.Background(), off); err != nil {
		t.Fatalf("OffboardTenant: %v", err)
	}
	if got := org.groupNames(); !slices.Equal(got, []string{"Engineering"}) {
		t.Errorf("groups left = %v, want the group that was there before", got)
	}
}

func TestServer_OffboardKeepsGroupAnotherAppUses(t *testing.T) {
	org := newOktaOrg(t)
	srv, _ := newTestServer(t, org)
	_, off1 := onboardOrg(t, srv, "t1", "Shared", "T1 Users")
	on2, _ := onboardOrg(t, srv, "t2", "Shared")
	if _, err := srv.OffboardTenant(context.Background(), off1); err != nil {
		t.Fatalf("OffboardTenant: %v", err)
	}
	if got := org.groupNames(); !slices.Equal(got, []string{"Shared"}) {
		t.Errorf("groups left = %v, want the one the second tenant's app uses", got)
	}
	if a := org.app(on2.GetClientId()); a == nil || a.status != "ACTIVE" {
		t.Errorf("the second tenant's app = %+v, want it active", a)
	}
}

func TestServer_OffboardStopsLoginsFirstAndCanBeRepeated(t *testing.T) {
	org := newOktaOrg(t)
	srv, _ := newTestServer(t, org)
	on, off := onboardOrg(t, srv, "t1", "T1 Admins", "T1 Users")
	failing := "DELETE /api/v1/groups/" + on.GetGroups()[1].GetId()
	org.setFail(failing, http.StatusInternalServerError)

	resp, err := srv.OffboardTenant(context.Background(), off)
	wantCode(t, "OffboardTenant", resp, err, codes.Unavailable)
	if a := org.app(on.GetClientId()); a == nil || a.status != "INACTIVE" {
		t.Fatalf("app after a failed offboarding = %+v, want it kept and inactive", a)
	}

	org.setFail(failing, 0)
	if _, err := srv.OffboardTenant(context.Background(), off); err != nil {
		t.Fatalf("repeated OffboardTenant: %v", err)
	}
	if a, groups := org.app(on.GetClientId()), org.groupNames(); a != nil || len(groups) != 0 {
		t.Errorf("after the repeat: app %+v and groups %v, want none", a, groups)
	}
}

func TestServer_OffboardMapsOktaFailures(t *testing.T) {
	const policies = "GET /api/v1/authorizationServers/default/policies"
	cases := []struct {
		name    string
		request string
		status  int
		want    codes.Code
	}{
		{"app listing forbidden", "GET /api/v1/apps", http.StatusForbidden, codes.PermissionDenied},
		{"app listing fails", "GET /api/v1/apps", http.StatusInternalServerError, codes.Unavailable},
		{"policy listing fails", policies, http.StatusBadGateway, codes.Unavailable},
		{"policy listing refused", policies, http.StatusBadRequest, codes.FailedPrecondition},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			org := newOktaOrg(t)
			srv, _ := newTestServer(t, org)
			on, off := onboardOrg(t, srv, "t1", "T1 Users")
			org.setFail(tc.request, tc.status)
			resp, err := srv.OffboardTenant(context.Background(), off)
			wantCode(t, "OffboardTenant", resp, err, tc.want)
			if org.app(on.GetClientId()) == nil || len(org.groupNames()) != 1 {
				t.Error("a failed offboarding deleted the app or its group")
			}
		})
	}
}

func TestServer_OffboardRefusesUnknownClientID(t *testing.T) {
	org := newOktaOrg(t)
	srv, _ := newTestServer(t, org)
	_, off := onboardOrg(t, srv, "t1", "T1 Users")
	org.takeWrites()
	off.ClientId = "client-other"
	resp, err := srv.OffboardTenant(context.Background(), off)
	wantCode(t, "OffboardTenant", resp, err, codes.NotFound)
	if w := org.takeWrites(); len(w) != 0 {
		t.Errorf("a refused offboarding wrote %v, want nothing", w)
	}
}

func TestServer_OffboardRefusesBadInput(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*idpv1.OffboardTenantRequest)
	}{
		{"no tenant", func(r *idpv1.OffboardTenantRequest) { r.TenantId = "" }},
		{"no credential", func(r *idpv1.OffboardTenantRequest) { r.Credential = nil }},
		{"no client ID", func(r *idpv1.OffboardTenantRequest) { r.ClientId = "" }},
		{"crafted org", func(r *idpv1.OffboardTenantRequest) { r.Org = "legit.okta.com@attacker.example" }},
		{"group with no ID", func(r *idpv1.OffboardTenantRequest) { r.Groups[0].Id = "" }},
		{"group ID that leaves its path", func(r *idpv1.OffboardTenantRequest) { r.Groups[0].Id = "../users/u1" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, ct := newTestServer(t, newOktaOrg(t))
			req := &idpv1.OffboardTenantRequest{
				TenantId: "t1", Org: "acme", ClientId: "client1",
				Groups:     []*idpv1.ProvisionedGroup{{Name: "T1 Users", Id: "grp1"}},
				Credential: &idpv1.ProviderCredential{ApiToken: serverTestToken},
			}
			tc.mutate(req)
			resp, err := srv.OffboardTenant(context.Background(), req)
			wantCode(t, "OffboardTenant", resp, err, codes.InvalidArgument)
			if n := ct.count(); n != 0 {
				t.Errorf("a refused request sent %d requests to Okta, want none", n)
			}
		})
	}
}

func TestServer_OffboardKeepsCancellation(t *testing.T) {
	srv, _ := newTestServer(t, newOktaOrg(t))
	_, off := onboardOrg(t, srv, "t1", "T1 Users")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resp, err := srv.OffboardTenant(ctx, off)
	wantCode(t, "OffboardTenant", resp, err, codes.Canceled)
}

// A listing that never ends, or whose next page cannot be read, is an error:
// it must not read as "no such app".
func TestServer_OffboardRefusesUnendingListing(t *testing.T) {
	for name, link := range map[string]string{
		"always a next page": `<https://acme.okta.com/api/v1/apps?after=x>; rel="next"`,
		"next has no cursor": `<https://acme.okta.com/api/v1/apps>; rel="next"`,
		"next is not a URL":  `<https://acme.okta.com/%zz>; rel="next"`,
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Link", link)
				writeJSON(w, http.StatusOK, []any{})
			}))
			resp, err := srv.OffboardTenant(context.Background(), &idpv1.OffboardTenantRequest{
				TenantId: "t1", Org: "acme", ClientId: "client1", Credential: &idpv1.ProviderCredential{ApiToken: serverTestToken},
			})
			wantCode(t, "OffboardTenant", resp, err, codes.Unavailable)
		})
	}
}
