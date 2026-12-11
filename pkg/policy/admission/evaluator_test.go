package admission

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// hmacKey stands in for go-xkms: one key for every tenant.
type hmacKey []byte

func (k hmacKey) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	m := hmac.New(sha256.New, k)
	m.Write(payload)
	return "test", m.Sum(nil), nil
}

func (k hmacKey) Verify(ctx context.Context, tenant, _ string, payload, sig []byte) error {
	_, want, _ := k.Sign(ctx, tenant, payload)
	if !hmac.Equal(want, sig) {
		return errors.New("mismatch")
	}
	return nil
}

// intakeRunner is a runner whose unbound jobs are new intake.
type intakeRunner struct{ name string }

func (r intakeRunner) Name() string                                           { return r.name }
func (intakeRunner) States() []orchestration.JobStateSpec                     { return nil }
func (intakeRunner) Validate(context.Context, *orchestration.JobConfig) error { return nil }
func (intakeRunner) Run(context.Context, *orchestration.JobRun) error         { return nil }

// finishingRunner is a runner whose unbound jobs finish work already started.
type finishingRunner struct{ intakeRunner }

func (finishingRunner) FinishesStartedWork() bool { return true }

var (
	_ orchestration.JobRunner         = intakeRunner{}
	_ orchestration.StartedWorkRunner = finishingRunner{}
)

func load(t *testing.T, spec string) (*policy.Engine, *policy.Loaded, error) {
	t.Helper()
	ctx := context.Background()
	key := hmacKey("admission-policy-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindAdmission, Name: "admission", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	return e, l, err
}

func TestAdmissionKindDecisions(t *testing.T) {
	const open, closed = `{"intake":"open"}`, `{"intake":"closed"}`
	intake := intakeRunner{name: "intake-runner"}
	finisher := finishingRunner{intakeRunner{name: "finishing-runner"}}
	newTask := &orchestration.Task{ID: "new"}
	startedTask := &orchestration.Task{ID: "started", Attempts: 1}
	openProject := func() *orchestration.Project {
		return &orchestration.Project{ID: "p", TenantID: "acme"}
	}
	parkedProject := func() *orchestration.Project {
		return &orchestration.Project{ID: "p", TenantID: "acme", Parked: true,
			ParkedAt: time.Unix(1700000000, 0), ParkedBy: "operator"}
	}
	cases := []struct {
		name    string
		spec    string
		project *orchestration.Project
		runner  orchestration.JobRunner
		task    *orchestration.Task
		allow   bool
		reason  string
	}{
		{"open intake, open project admits a new task", open, openProject(), nil, newTask, true, ""},
		{"open intake cannot open a parked project", open, parkedProject(), nil, newTask, false, "parked"},
		{"open intake, parked project admits a started task", open, parkedProject(), nil, startedTask, true, ""},
		{"closed intake denies a new task", closed, openProject(), nil, newTask, false, "has not started"},
		{"closed intake denies an intake job", closed, openProject(), intake, nil, false, "intake-runner"},
		{"closed intake admits a started task", closed, openProject(), nil, startedTask, true, ""},
		{"closed intake admits a finishing job", closed, openProject(), finisher, nil, true, ""},
		{"closed intake, nil project denies a new task", closed, nil, nil, newTask, false, "has not started"},
		{"closed intake, parked project denies a new task", closed, parkedProject(), nil, newTask, false, "operator"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, l, err := load(t, tc.spec)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			var wasParked bool
			if tc.project != nil {
				wasParked = tc.project.Parked
			}
			req := Request{TenantID: "acme", ProjectID: "p", Project: tc.project, Runner: tc.runner, Task: tc.task}
			d, err := e.Evaluate(context.Background(), l, req)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.reason) || d.Kind != policy.KindAdmission {
				t.Errorf("decision = %+v, want allow=%v reason~%q", d, tc.allow, tc.reason)
			}
			if tc.project != nil && tc.project.Parked != wasParked {
				t.Errorf("Evaluate changed the caller's Project.Parked: %v, was %v", tc.project.Parked, wasParked)
			}
		})
	}
}

func TestAdmissionKindRefusesBadSpec(t *testing.T) {
	for _, spec := range []string{`{}`, `{"intake":null}`, `{"intake":""}`, `{"intake":"ajar"}`,
		`{"intake":"open","extra":1}`, `[]`} {
		if _, _, err := load(t, spec); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Errorf("spec %s: Load err = %v, want ErrInvalidSpec", spec, err)
		}
	}
}

func TestAdmissionKindRefusesWrongInput(t *testing.T) {
	e, l, err := load(t, `{"intake":"open"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(context.Background(), l, "p"); err == nil {
		t.Error("Evaluate accepted a non-Request input")
	}
}
