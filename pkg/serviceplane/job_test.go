package serviceplane

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

func validJob() *JobManifest {
	m := validManifest()
	m.Name = "nightly"
	m.Ports = nil
	return &JobManifest{Manifest: *m, Completions: intp(4), Parallelism: intp(2)}
}

func intp(v int) *int { return &v }

func int64p(v int64) *int64 { return &v }

func TestJobManifest_Validate(t *testing.T) {
	if err := validJob().Validate(); err != nil {
		t.Fatalf("valid job refused: %v", err)
	}
	defaults := validJob()
	defaults.Completions, defaults.Parallelism = nil, nil
	if err := defaults.Validate(); err != nil {
		t.Fatalf("job with defaults refused: %v", err)
	}
	if defaults.completionsOrDefault() != 1 || defaults.parallelismOrDefault() != 1 ||
		defaults.backoffLimitOrDefault() != defaultBackoffLimit || defaults.restartPolicyOrDefault() != RestartOnFailure {
		t.Fatalf("defaults = %d %d %d %s", defaults.completionsOrDefault(), defaults.parallelismOrDefault(),
			defaults.backoffLimitOrDefault(), defaults.restartPolicyOrDefault())
	}
	ok := []func(*JobManifest){
		func(j *JobManifest) { j.BackoffLimit = intp(0) },
		func(j *JobManifest) { j.RestartPolicy = RestartNever },
		func(j *JobManifest) { j.Schedule = "*/5 * * * *" },
		func(j *JobManifest) { j.Schedule = "@hourly" },
		func(j *JobManifest) { j.ActiveDeadlineSeconds = int64p(60) },
		func(j *JobManifest) { j.Parallelism = intp(4) },
	}
	for i, mutate := range ok {
		j := validJob()
		mutate(j)
		if err := j.Validate(); err != nil {
			t.Errorf("case %d refused: %v", i, err)
		}
	}
	bad := map[string]func(*JobManifest){
		"name":                          func(j *JobManifest) { j.Name = "Not_A_Label" },
		"containers[0].image.reference": func(j *JobManifest) { j.Containers[0].Image.Reference = "" },
		"class":                         func(j *JobManifest) { j.Class = ClassBroker },
		"completions":                   func(j *JobManifest) { j.Completions = intp(-1) },
		"parallelism":                   func(j *JobManifest) { j.Parallelism = intp(5) },
		"backoff_limit":                 func(j *JobManifest) { j.BackoffLimit = intp(-1) },
		"active_deadline_seconds":       func(j *JobManifest) { j.ActiveDeadlineSeconds = int64p(-1) },
		"restart_policy":                func(j *JobManifest) { j.RestartPolicy = RestartAlways },
		"schedule":                      func(j *JobManifest) { j.Schedule = "every tuesday" },
	}
	for field, mutate := range bad {
		j := validJob()
		mutate(j)
		err := j.Validate()
		wantErr(t, err, ErrInvalidManifest)
		var me *ManifestError
		if !errors.As(err, &me) || me.Field != field {
			t.Errorf("%s: error = %v, want field %q", field, err, field)
		}
	}
	unknown := validJob()
	unknown.RestartPolicy = "Sometimes"
	wantErr(t, unknown.Validate(), ErrInvalidManifest)
	negParallel := validJob()
	negParallel.Parallelism = intp(-1)
	wantErr(t, negParallel.Validate(), ErrInvalidManifest)
}

// TestJobManifest_RefusesPorts proves a job with a well-formed service port
// is refused on signing and on verification (#3724): a job has no ports.
func TestJobManifest_RefusesPorts(t *testing.T) {
	j := validJob()
	j.Ports = []Port{{Name: "https", Port: 8443, Protocol: "tcp"}}
	if err := j.Manifest.Validate(); err != nil {
		t.Fatalf("the port is not well formed: %v", err)
	}
	var me *ManifestError
	if err := j.Validate(); !errors.As(err, &me) || me.Field != "ports" {
		t.Fatalf("Validate = %v, want field ports", err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SignJob(j, "k1", key); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("SignJob = %v, want ErrInvalidManifest", err)
	}
	payload, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(key, append([]byte(jobDomain), payload...))
	_, err = Keyring{"k1": pub}.VerifyJob(&SignedJob{Payload: payload, KeyID: "k1", Signature: sig})
	if !errors.As(err, &me) || me.Field != "ports" {
		t.Fatalf("VerifyJob = %v, want field ports", err)
	}
}

// TestJobManifest_ExplicitZeroLimits proves an explicit zero is refused,
// not read as omitted (#3724): signing refuses it and the signed decoder
// refuses it, so a zero deadline never becomes an unbounded run.
func TestJobManifest_ExplicitZeroLimits(t *testing.T) {
	zero := map[string]func(*JobManifest){
		"completions":             func(j *JobManifest) { j.Completions = intp(0) },
		"parallelism":             func(j *JobManifest) { j.Parallelism = intp(0) },
		"active_deadline_seconds": func(j *JobManifest) { j.ActiveDeadlineSeconds = int64p(0) },
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring := Keyring{"k1": pub}
	for field, mutate := range zero {
		j := validJob()
		mutate(j)
		var me *ManifestError
		if err := j.Validate(); !errors.As(err, &me) || me.Field != field {
			t.Errorf("%s: Validate = %v, want field %q", field, err, field)
		}
		if _, err := SignJob(j, "k1", key); !errors.Is(err, ErrInvalidManifest) {
			t.Errorf("%s: SignJob = %v, want ErrInvalidManifest", field, err)
		}
		// A payload carrying the explicit zero, signed by a trusted key,
		// is refused on verification.
		body, err := json.Marshal(validJob())
		if err != nil {
			t.Fatal(err)
		}
		var raw map[string]any
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatal(err)
		}
		raw[field] = 0
		payload, _ := json.Marshal(raw)
		sig := ed25519.Sign(key, append([]byte(jobDomain), payload...))
		_, err = ring.VerifyJob(&SignedJob{Payload: payload, KeyID: "k1", Signature: sig})
		if !errors.As(err, &me) || me.Field != field {
			t.Errorf("%s: VerifyJob = %v, want field %q", field, err, field)
		}
	}
	omitted := validJob()
	omitted.Completions, omitted.Parallelism, omitted.ActiveDeadlineSeconds = nil, nil, nil
	sj, err := SignJob(omitted, "k1", key)
	if err != nil {
		t.Fatalf("omitted limits refused: %v", err)
	}
	got, err := ring.VerifyJob(sj)
	if err != nil {
		t.Fatalf("VerifyJob: %v", err)
	}
	if got.Completions != nil || got.Parallelism != nil || got.ActiveDeadlineSeconds != nil {
		t.Fatalf("omitted limits came back present: %+v", got)
	}
}

// TestDecodeJobManifest_RefusesExplicitNullLimits: an explicit null on a
// limit is refused naming the field, never read as the field omitted.
func TestDecodeJobManifest_RefusesExplicitNullLimits(t *testing.T) {
	body, err := json.Marshal(validJob())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"completions", "parallelism", "backoff_limit", "active_deadline_seconds"} {
		var raw map[string]any
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatal(err)
		}
		raw[field] = nil
		payload, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeJobManifest(payload)
		var me *ManifestError
		if !errors.As(err, &me) || me.Field != field {
			t.Errorf("%s: decodeJobManifest = %+v, %v; want a refusal naming %q", field, got, err, field)
		}
	}
	if _, err := decodeJobManifest(body); err != nil {
		t.Fatalf("decodeJobManifest of a valid job: %v", err)
	}
}

// TestDecodeJobManifest_RefusesNullAndRepeatedLimitsInAnySpelling pins
// #3735 and #3743: the struct decoder matches keys case-insensitively and
// keeps the last of repeated keys, so a null limit in another spelling, or
// a limit repeated with a null after a value, would read as omitted. Each
// is refused naming the field, and so is a limit given more than once.
func TestDecodeJobManifest_RefusesNullAndRepeatedLimitsInAnySpelling(t *testing.T) {
	j := validJob()
	one, deadline := 1, int64(30)
	j.Completions, j.Parallelism, j.ActiveDeadlineSeconds = &one, nil, &deadline
	body, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	with := func(extra string) []byte {
		return append(append([]byte{}, body[:len(body)-1]...), []byte(","+extra+"}")...)
	}
	cases := []struct {
		name, extra, field string
	}{
		{"upper-case null", `"Parallelism":null`, "parallelism"},
		{"mixed-case null", `"Backoff_Limit":null`, "backoff_limit"},
		{"unicode-folded null", `"bac\u212aoff_limit":null`, "backoff_limit"},
		{"null after a value", `"ACTIVE_DEADLINE_SECONDS":null`, "active_deadline_seconds"},
		{"value repeated", `"completions":2`, "completions"},
		{"value repeated in another case", `"COMPLETIONS":2`, "completions"},
	}
	for _, tc := range cases {
		got, err := decodeJobManifest(with(tc.extra))
		var me *ManifestError
		if !errors.As(err, &me) || me.Field != tc.field {
			t.Errorf("%s: decodeJobManifest = %+v, %v; want a refusal naming %q", tc.name, got, err, tc.field)
		}
	}
	if _, err := decodeJobManifest(with(`"Parallelism":1`)); err != nil {
		t.Fatalf("decodeJobManifest of a limit once in another case: %v", err)
	}
}

func TestJobManifest_PlacementRequestGroup(t *testing.T) {
	j := validJob()
	j.Namespace = "batch"
	j.Placement.Strategy = placement.StrategyBinPack
	j.Placement.Spread = &placement.SpreadConstraint{TopologyKey: "zone", MaxSkew: 1}
	if got := j.FullName(); got != "nightly.batch" {
		t.Fatalf("FullName = %q, want nightly.batch", got)
	}
	req, err := j.PlacementRequest("nightly.batch-1-0-0")
	if err != nil {
		t.Fatalf("PlacementRequest: %v", err)
	}
	if req.Group != "nightly.batch" || req.WorkloadID != "nightly.batch-1-0-0" {
		t.Fatalf("group %q workload %q", req.Group, req.WorkloadID)
	}
	if req.Strategy != placement.StrategyBinPack || req.Spread == nil || req.Spread.TopologyKey != "zone" {
		t.Fatalf("placement not carried: %+v", req)
	}
	if req.Resources[PlacementResourceCPU] != j.Resources.MilliCPU || req.Resources[PlacementResourceMemory] != j.Resources.MemoryBytes {
		t.Fatalf("resources = %v", req.Resources)
	}
	if len(req.Constraints) != 1 || req.Constraints[0].Key != "zone" {
		t.Fatalf("constraints = %+v", req.Constraints)
	}
	if _, err := j.PlacementRequest(""); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("empty instance: error = %v", err)
	}
	self := validJob()
	self.Placement.AntiAffinity = []placement.AffinityTerm{{Group: self.FullName(), Required: true}}
	wantErr(t, self.Validate(), ErrInvalidManifest)
}

func TestVerifyJob_RefusesTampered(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring := Keyring{"k1": pub}
	sj, err := SignJob(validJob(), "k1", key)
	if err != nil {
		t.Fatalf("SignJob: %v", err)
	}
	got, err := ring.VerifyJob(sj)
	if err != nil {
		t.Fatalf("VerifyJob: %v", err)
	}
	if got.FullName() != "nightly.default" || got.completionsOrDefault() != 4 || got.parallelismOrDefault() != 2 {
		t.Fatalf("verified job = %+v", got)
	}

	tampered := *sj
	var raw map[string]any
	if err := json.Unmarshal(sj.Payload, &raw); err != nil {
		t.Fatal(err)
	}
	raw["completions"] = 400
	tampered.Payload, _ = json.Marshal(raw)
	_, err = ring.VerifyJob(&tampered)
	wantErr(t, err, ErrSignature)

	badSig := *sj
	badSig.Signature = append([]byte(nil), sj.Signature...)
	badSig.Signature[0] ^= 0xff
	_, err = ring.VerifyJob(&badSig)
	wantErr(t, err, ErrSignature)

	otherKey := *sj
	otherKey.KeyID = "k2"
	_, err = ring.VerifyJob(&otherKey)
	wantErr(t, err, ErrSignature)

	_, err = ring.VerifyJob(nil)
	wantErr(t, err, ErrSignature)

	// A service manifest's signature never verifies as a job, nor a job's
	// as a service manifest: the domains differ.
	sm, err := Sign(&validJob().Manifest, "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ring.VerifyJob(&SignedJob{Payload: sm.Payload, KeyID: sm.KeyID, Signature: sm.Signature})
	wantErr(t, err, ErrSignature)
	_, err = ring.Verify(&SignedManifest{Payload: sj.Payload, KeyID: sj.KeyID, Signature: sj.Signature})
	wantErr(t, err, ErrSignature)

	// A signed payload that does not validate is refused after the
	// signature checks.
	invalid := validJob()
	invalid.RestartPolicy = RestartAlways
	body, _ := json.Marshal(invalid)
	sig := ed25519.Sign(key, append([]byte(jobDomain), body...))
	_, err = ring.VerifyJob(&SignedJob{Payload: body, KeyID: "k1", Signature: sig})
	wantErr(t, err, ErrInvalidManifest)

	_, err = SignJob(validJob(), "", key)
	wantErr(t, err, ErrConfig)
}

func TestJobManifest_RestartPolicyIsTheJobs(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring := Keyring{"k1": pub}
	j := validJob()
	j.RestartPolicy = RestartOnFailure
	sj, err := SignJob(j, "k1", key)
	if err != nil {
		t.Fatalf("SignJob: %v", err)
	}
	got, err := ring.VerifyJob(sj)
	if err != nil {
		t.Fatalf("VerifyJob: %v", err)
	}
	if got.RestartPolicy != RestartOnFailure || got.Manifest.RestartPolicy != "" {
		t.Fatalf("verified job policy = %q, embedded %q; want OnFailure on the job's field and the embedded one empty",
			got.RestartPolicy, got.Manifest.RestartPolicy)
	}

	// A job has one restart policy, its own: the embedded manifest's is
	// refused.
	for _, p := range []RestartPolicy{RestartOnFailure, RestartNever, RestartAlways} {
		embedded := validJob()
		embedded.Manifest.RestartPolicy = p
		var me *ManifestError
		err := embedded.Validate()
		if !errors.As(err, &me) || me.Field != "restartPolicy" || !errors.Is(err, ErrInvalidManifest) {
			t.Fatalf("embedded policy %q: Validate = %v, want a ManifestError on restartPolicy", p, err)
		}
		if _, err := SignJob(embedded, "k1", key); !errors.Is(err, ErrInvalidManifest) {
			t.Fatalf("embedded policy %q: SignJob = %v, want ErrInvalidManifest", p, err)
		}
	}
}

func TestStore_JobRunRoundTrip(t *testing.T) {
	ctx := callertest.APIContext()
	g := &memGuard{kv: kvstore.NewMemory()}
	store, err := NewStore(g, g.kv)
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	m := validJob()
	m.BackoffLimit = intp(0)
	sj, err := SignJob(m, "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	job := &Job{Tenant: "acme", Name: "nightly", Signed: *sj, Manifest: *m, Generation: "g1", CreatedAt: now, UpdatedAt: now}
	cur, err := store.createJob(ctx, job)
	if err != nil {
		t.Fatalf("createJob: %v", err)
	}
	_, err = store.createJob(ctx, job)
	wantErr(t, err, errJobExists)

	got, err := store.job(ctx, "acme", "nightly")
	if err != nil {
		t.Fatalf("Job: %v", err)
	}
	if got.Generation != "g1" || got.Manifest.FullName() != "nightly.default" || got.Manifest.backoffLimitOrDefault() != 0 {
		t.Fatalf("job = %+v", got)
	}
	_, err = store.job(ctx, "acme", "absent")
	wantErr(t, err, errJobNotFound)
	_, err = store.job(ctx, "acme", "a/b")
	wantErr(t, err, errJobNotFound)

	next := *cur.job
	next.Runs = 1
	cur2, err := store.swapJob(ctx, "run", cur, &next)
	if err != nil {
		t.Fatalf("swapJob: %v", err)
	}
	_, err = store.swapJob(ctx, "run", cur, &next)
	wantErr(t, err, ErrConflict)

	exit0, exit1 := 0, 1
	run := &JobRun{
		Tenant: "acme", Name: "nightly", ID: runID("g1", next.Runs), Generation: "g1", Phase: runRunning, StartedAt: now,
		Instances: []JobInstance{
			{ID: "nightly.default-1-0-0", Index: 0, Node: "n1", Phase: instanceSucceeded, ExitCode: &exit0},
			{ID: "nightly.default-1-1-0", Index: 1, Node: "n2", Phase: instancePlaced},
		},
		Succeeded: 1,
	}
	rcur, err := store.createRun(ctx, run)
	if err != nil {
		t.Fatalf("createRun: %v", err)
	}
	_, err = store.createRun(ctx, run)
	wantErr(t, err, errRunExists)

	done := *rcur.run
	done.Instances = append([]JobInstance(nil), rcur.run.Instances...)
	done.Instances[1].Phase = instanceFailed
	done.Instances[1].ExitCode = &exit1
	done.Failed = 1
	done.Phase = runFailed
	finished := now.Add(time.Minute)
	done.FinishedAt = &finished
	done.Reason = "backoff limit reached"
	if _, err := store.swapRun(ctx, "reconcile", rcur, &done); err != nil {
		t.Fatalf("swapRun: %v", err)
	}
	_, err = store.swapRun(ctx, "reconcile", rcur, &done)
	wantErr(t, err, ErrConflict)

	back, err := store.jobRun(ctx, "acme", "nightly", runID("g1", 1))
	if err != nil {
		t.Fatalf("JobRun: %v", err)
	}
	if !back.Phase.done() || back.Phase != runFailed || back.Failed != 1 || back.Succeeded != 1 ||
		len(back.Instances) != 2 || *back.Instances[0].ExitCode != 0 || *back.Instances[1].ExitCode != 1 ||
		!back.Instances[1].Phase.done() || back.Instances[1].Node != "n2" || !back.FinishedAt.Equal(finished) {
		t.Fatalf("run read back = %+v", back)
	}
	if runRunning.done() || instancePlaced.done() || instanceRunning.done() {
		t.Fatal("a running run or a placed or running instance reads as done")
	}
	_, err = store.jobRun(ctx, "acme", "nightly", runID("g1", 9))
	wantErr(t, err, errRunNotFound)

	// A second job's run and a service record never appear in this job's
	// runs or the tenant's jobs.
	other := &JobRun{Tenant: "acme", Name: "nightly-2", ID: runID("g9", 1), Generation: "g9", Phase: runRunning, StartedAt: now}
	if _, err := store.createRun(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := store.create(ctx, &Service{Tenant: "acme", Name: "nightly", State: StateRunning}); err != nil {
		t.Fatal(err)
	}
	runs, err := store.jobRuns(ctx, "acme", "nightly")
	if err != nil || len(runs) != 1 || runs[0].ID != runID("g1", 1) || runs[0].Phase != runFailed {
		t.Fatalf("JobRuns = %+v, %v", runs, err)
	}
	all, err := store.listAllRuns(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("listAllRuns = %d, %v", len(all), err)
	}
	jobs, err := store.jobs(ctx, "acme")
	if err != nil || len(jobs) != 1 || jobs[0].Runs != 1 {
		t.Fatalf("Jobs = %+v, %v", jobs, err)
	}

	if err := store.removeJob(ctx, "undeploy", cur); !errors.Is(err, ErrConflict) {
		t.Fatalf("removeJob of a stale read: %v", err)
	}
	if err := store.removeJob(ctx, "undeploy", cur2); err != nil {
		t.Fatalf("removeJob: %v", err)
	}
	if err := store.removeJob(ctx, "undeploy", cur2); err != nil {
		t.Fatalf("removeJob of a removed job: %v", err)
	}
	_, err = store.job(ctx, "acme", "nightly")
	wantErr(t, err, errJobNotFound)

	// The job deployed again under the same name is a new generation: its
	// first run opens beside the run the undeploy left (#3724).
	again := &Job{Tenant: "acme", Name: "nightly", Signed: *sj, Manifest: *m, Generation: "g2", CreatedAt: now, UpdatedAt: now}
	if _, err := store.createJob(ctx, again); err != nil {
		t.Fatalf("createJob of the new generation: %v", err)
	}
	first := &JobRun{Tenant: "acme", Name: "nightly", ID: runID(again.Generation, again.Runs+1), Generation: "g2", Phase: runRunning, StartedAt: now}
	if _, err := store.createRun(ctx, first); err != nil {
		t.Fatalf("createRun of the new generation's first run: %v", err)
	}
	if old, err := store.jobRun(ctx, "acme", "nightly", runID("g1", 1)); err != nil || old.Generation != "g1" || old.Phase != runFailed {
		t.Fatalf("the old generation's run = %+v, %v", old, err)
	}
	// A run whose ID is not of its generation is refused.
	stray := &JobRun{Tenant: "acme", Name: "nightly", ID: runID("g1", 2), Generation: "g2", Phase: runRunning, StartedAt: now}
	_, err = store.createRun(ctx, stray)
	wantErr(t, err, errRunNotFound)
	stray.ID, stray.Generation = "0000000002", ""
	_, err = store.createRun(ctx, stray)
	wantErr(t, err, errRunNotFound)
}

// TestRunIDOf_RefusesOtherGeneration: a run ID is of a generation only in
// the exact form runID writes for it.
func TestRunIDOf_RefusesOtherGeneration(t *testing.T) {
	if !runIDOf(runID("a", 1), "a") || !runIDOf(runID("a-b", 7), "a-b") {
		t.Fatal("a run ID is not of its own generation")
	}
	for _, id := range []string{
		runID("a-b", 1), "a-", "a-1", "a-00000000001", "a-000000000x", "a-0000000001-x", "a-+000000001", "0000000001", "b-0000000001",
	} {
		if runIDOf(id, "a") {
			t.Errorf("runIDOf(%q, %q) = true", id, "a")
		}
	}
	if runIDOf(runID("", 1), "") {
		t.Error("a run ID is of the empty generation")
	}
}

// TestStore_RefusesRunOfAnotherGeneration: the store refuses a run whose ID
// is of another generation, even one its own generation prefixes.
func TestStore_RefusesRunOfAnotherGeneration(t *testing.T) {
	ctx := callertest.APIContext()
	g := &memGuard{kv: kvstore.NewMemory()}
	store, err := NewStore(g, g.kv)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	foreign := &JobRun{Tenant: "acme", Name: "nightly", ID: runID("a-b", 1), Generation: "a", Phase: runRunning, StartedAt: now}
	_, err = store.createRun(ctx, foreign)
	wantErr(t, err, errRunNotFound)
	own := &JobRun{Tenant: "acme", Name: "nightly", ID: runID("a", 1), Generation: "a", Phase: runRunning, StartedAt: now}
	if _, err := store.createRun(ctx, own); err != nil {
		t.Fatalf("createRun of the generation's own run: %v", err)
	}
}

// TestJobVerbs_RefuseMissingCapability: a plane whose verifier verifies no
// signed jobs, or whose launcher reports no exits, answers ErrConfig rather
// than panicking. NewPlane refuses such a plane, so the fields are set here.
func TestJobVerbs_RefuseMissingCapability(t *testing.T) {
	type bareVerifier struct{ Verifier }
	type bareLauncher struct{ Launcher }
	type barePlacer struct{ Placer }
	cases := map[string]func(t *testing.T, p *Plane) error{
		"verifier without jobs": func(t *testing.T, p *Plane) error {
			p.verifier = bareVerifier{}
			_, err := p.DeployJob(callertest.APIContext(), "acme", &SignedJob{})
			return err
		},
		"launcher without exits": func(t *testing.T, p *Plane) error {
			p.launcher = bareLauncher{}
			run := &JobRun{Tenant: "acme", Name: "nightly", ID: runID("a", 1), Generation: "a", Phase: runRunning, StartedAt: time.Now().UTC()}
			if _, err := p.store.createRun(callertest.APIContext(), run); err != nil {
				t.Fatal(err)
			}
			return p.reconcileRun(callertest.APIContext(), run.Tenant, run.Name, run.ID)
		},
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			g := &memGuard{kv: kvstore.NewMemory()}
			store, err := NewStore(g, g.kv)
			if err != nil {
				t.Fatal(err)
			}
			p := &Plane{store: store, placer: barePlacer{}, node: "n1"}
			if err := call(t, p); !errors.Is(err, ErrConfig) {
				t.Fatalf("err = %v, want ErrConfig", err)
			}
		})
	}
}

// TestStore_RunUpdateKeepsItsIdentity pins #3735 and #3743: an update can
// change a run's state, never its tenant, job name, ID or generation.
func TestStore_RunUpdateKeepsItsIdentity(t *testing.T) {
	ctx := callertest.APIContext()
	g := &memGuard{kv: kvstore.NewMemory()}
	store, err := NewStore(g, g.kv)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	run := &JobRun{Tenant: "acme", Name: "nightly", ID: runID("a", 1), Generation: "a", Phase: runRunning, StartedAt: now}
	cur, err := store.createRun(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*JobRun){
		"generation": func(r *JobRun) { r.Generation = "b" },
		"id":         func(r *JobRun) { r.ID = runID("a", 2) },
		"name":       func(r *JobRun) { r.Name = "weekly" },
		"tenant":     func(r *JobRun) { r.Tenant = "other" },
	} {
		next := *run
		change(&next)
		if _, err := store.swapRun(ctx, "run", cur, &next); !errors.Is(err, ErrStore) {
			t.Errorf("swapRun changing the %s: %v; want ErrStore", name, err)
		}
	}
	got, err := store.jobRun(ctx, "acme", "nightly", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Generation != "a" {
		t.Fatalf("stored run generation = %q, want %q", got.Generation, "a")
	}
	next := *run
	next.Phase = runSucceeded
	if _, err := store.swapRun(ctx, "run", cur, &next); err != nil {
		t.Fatalf("swapRun of the run's own state: %v", err)
	}
}
