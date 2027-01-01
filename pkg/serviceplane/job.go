package serviceplane

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
)

// RestartPolicy says what becomes of a failed instance. For a job, an
// instance fails when it exits non-zero; the job takes OnFailure or Never,
// and empty is OnFailure (JobManifest.RestartPolicy). For a service, an
// instance fails when a container exits or its liveness or startup probe
// fails; the service takes Always, OnFailure or Never, and empty is Always
// (Manifest.RestartPolicy).
type RestartPolicy string

const (
	// RestartOnFailure runs a failed instance again, as a new attempt,
	// until the job's backoff limit is spent. The default for a job.
	RestartOnFailure RestartPolicy = "OnFailure"
	// RestartNever leaves a failed instance failed; the run still starts a
	// replacement for its completion until the backoff limit is spent.
	RestartNever RestartPolicy = "Never"
	// RestartAlways is a service's policy; a job refuses it, since a unit
	// restarted on every exit never completes.
	RestartAlways RestartPolicy = "Always"
)

// defaultBackoffLimit is the number of failed instances a run tolerates
// when the manifest does not set one.
const defaultBackoffLimit = 6

// jobDomain separates a job manifest's signatures from a service
// manifest's: a signed service manifest never verifies as a job, nor the
// reverse.
const jobDomain = "quicbaas.serviceplane.job.v1\n"

// jobCron parses a job's schedule as the scheduler's engine does: five
// fields or a descriptor such as @hourly.
var jobCron = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// JobManifest is what a tenant signs to deploy a job: the unit a service
// manifest describes, and how many times and how widely it runs.
type JobManifest struct {
	// Manifest is the unit: its tenant, name, namespace, image, policies,
	// resources, volumes, role and placement, checked as a service's are.
	Manifest
	// Completions is the number of instances that must exit zero for a run
	// to succeed; nil is 1, and a value given must be 1 or more.
	Completions *int `json:"completions,omitempty"`
	// Parallelism bounds the instances of a run that run at once, 1 to
	// Completions; nil is 1, and a value given must be 1 or more.
	Parallelism *int `json:"parallelism,omitempty"`
	// BackoffLimit is the number of failed instances after which a run
	// fails; nil is defaultBackoffLimit, 0 fails the run at the first.
	BackoffLimit *int `json:"backoff_limit,omitempty"`
	// ActiveDeadlineSeconds bounds a run's duration from its start; a run
	// still going at the deadline fails. nil sets no deadline; a value
	// given must be 1 or more, so an explicit 0 is refused, never unbounded.
	ActiveDeadlineSeconds *int64 `json:"active_deadline_seconds,omitempty"`
	// Schedule is the scheduler cron expression that starts a run; empty
	// runs the job once when it is deployed.
	Schedule string `json:"schedule,omitempty"`
	// RestartPolicy is OnFailure or Never; empty is OnFailure.
	RestartPolicy RestartPolicy `json:"restart_policy,omitempty"`
}

// completionsOrDefault is the completions a run needs.
func (j *JobManifest) completionsOrDefault() int {
	if j.Completions == nil {
		return 1
	}
	return *j.Completions
}

// parallelismOrDefault is the number of instances a run runs at once.
func (j *JobManifest) parallelismOrDefault() int {
	if j.Parallelism == nil {
		return 1
	}
	return *j.Parallelism
}

// backoffLimitOrDefault is the number of failed instances a run tolerates.
func (j *JobManifest) backoffLimitOrDefault() int {
	if j.BackoffLimit == nil {
		return defaultBackoffLimit
	}
	return *j.BackoffLimit
}

// restartPolicyOrDefault is the job's restart policy.
func (j *JobManifest) restartPolicyOrDefault() RestartPolicy {
	if j.RestartPolicy == "" {
		return RestartOnFailure
	}
	return j.RestartPolicy
}

// FullName is the job's name qualified by its namespace, <name>.<namespace>:
// the group every instance of every run is placed in.
func (j *JobManifest) FullName() string {
	return j.Manifest.FullName()
}

// PlacementRequest is the request that places one instance of a run: the
// unit's resources and placement, with the job's full name as the group,
// so spread and anti-affinity count every instance of the job.
func (j *JobManifest) PlacementRequest(instance string) (*placement.PlacementRequest, error) {
	return j.Manifest.PlacementRequest(instance)
}

// Validate refuses the service-only scale and rollout, checks the unit as
// a service manifest is checked, then the job's own fields. SignJob
// validates first, so it never signs a job VerifyJob would refuse.
func (j *JobManifest) Validate() error {
	// The embedded manifest carries the service-only fields: a job's
	// instance count is its completions and parallelism, and a job is not
	// rolled out.
	switch {
	case j.Scale != nil:
		return &ManifestError{Field: "scale", Reason: jobServiceOnly["scale"]}
	case j.Rollout != nil:
		return &ManifestError{Field: "rollout", Reason: jobServiceOnly["rollout"]}
	case j.Manifest.RestartPolicy != "":
		// The embedded manifest's policy is signed as restartPolicy and the
		// job's own as restart_policy: a job has one restart policy, its
		// own, so the embedded one is refused.
		return &ManifestError{Field: "restartPolicy", Reason: "a job sets its own restart policy, JobManifest.RestartPolicy, not the embedded manifest's"}
	}
	if err := j.Manifest.Validate(); err != nil {
		return err
	}
	completions := j.completionsOrDefault()
	switch {
	case j.Class == ClassBroker:
		return &ManifestError{Field: "class", Reason: "a job runs in the standard class"}
	case len(j.Ports) > 0:
		return &ManifestError{Field: "ports", Reason: "a job declares no ports"}
	case j.Completions != nil && *j.Completions < 1:
		return &ManifestError{Field: "completions", Reason: "must be 1 or more"}
	case j.Parallelism != nil && *j.Parallelism < 1:
		return &ManifestError{Field: "parallelism", Reason: "must be 1 or more"}
	case j.parallelismOrDefault() > completions:
		return &ManifestError{Field: "parallelism", Reason: fmt.Sprintf("must not exceed completions (%d)", completions)}
	case j.BackoffLimit != nil && *j.BackoffLimit < 0:
		return &ManifestError{Field: "backoff_limit", Reason: "must be 0 or more"}
	case j.ActiveDeadlineSeconds != nil && *j.ActiveDeadlineSeconds < 1:
		return &ManifestError{Field: "active_deadline_seconds", Reason: "must be 1 or more"}
	}
	switch j.restartPolicyOrDefault() {
	case RestartOnFailure, RestartNever:
	case RestartAlways:
		return &ManifestError{Field: "restart_policy", Reason: "Always never completes; a job takes OnFailure or Never"}
	default:
		return &ManifestError{Field: "restart_policy", Reason: "must be OnFailure or Never"}
	}
	if j.Schedule != "" {
		if strings.TrimSpace(j.Schedule) != j.Schedule {
			return &ManifestError{Field: "schedule", Reason: "has leading or trailing space"}
		}
		if _, err := jobCron.Parse(j.Schedule); err != nil {
			return &ManifestError{Field: "schedule", Reason: "is not a cron expression: " + err.Error()}
		}
	}
	return nil
}

// SignedJob is a job manifest exactly as it was signed: the payload bytes
// are kept, so verification never depends on re-encoding.
type SignedJob struct {
	// Payload is the job manifest's JSON encoding the signature covers
	// (after the job domain prefix).
	Payload []byte `json:"payload"`
	// KeyID names the signing key in the verifier's keyring.
	KeyID string `json:"key_id"`
	// Signature is the signature over the job domain prefix and Payload.
	Signature []byte `json:"signature"`
}

// SignJob validates j and signs it with signer under keyID, as Sign signs a
// service manifest but under the job domain.
func SignJob(j *JobManifest, keyID string, signer crypto.Signer) (*SignedJob, error) {
	if signer == nil || strings.TrimSpace(keyID) == "" {
		return nil, fmt.Errorf("%w: a signer and a key id are required", ErrConfig)
	}
	if j == nil {
		return nil, &ManifestError{Field: "job", Reason: "is missing"}
	}
	if err := j.Validate(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(j)
	if err != nil {
		return nil, &ManifestError{Field: "job", Reason: "does not encode: " + err.Error()}
	}
	msg := append([]byte(jobDomain), body...)
	data, opts, err := digestFor(signer.Public(), msg)
	if err != nil {
		return nil, &SignatureError{KeyID: keyID, Reason: err.Error()}
	}
	sig, err := signer.Sign(rand.Reader, data, opts)
	if err != nil {
		return nil, &SignatureError{KeyID: keyID, Reason: "signing failed: " + err.Error()}
	}
	return &SignedJob{Payload: body, KeyID: keyID, Signature: sig}, nil
}

// VerifyJob checks the signature against the key sj names, under the job
// domain, then decodes the payload strictly and validates it.
func (k Keyring) VerifyJob(sj *SignedJob) (*JobManifest, error) {
	if sj == nil {
		return nil, &SignatureError{Reason: "no signed job"}
	}
	pub, ok := k[sj.KeyID]
	if !ok {
		return nil, &SignatureError{KeyID: sj.KeyID, Reason: "unknown key"}
	}
	msg := append([]byte(jobDomain), sj.Payload...)
	if !verifySignature(pub, msg, sj.Signature) {
		return nil, &SignatureError{KeyID: sj.KeyID, Reason: "signature mismatch"}
	}
	j, err := decodeJobManifest(sj.Payload)
	if err != nil {
		return nil, err
	}
	if err := j.Validate(); err != nil {
		return nil, err
	}
	return j, nil
}

// decodeJobManifest decodes a job manifest's payload strictly: an unknown
// field, trailing data, or the service-only scale or rollout key, null
// included, refuses it.
func decodeJobManifest(payload []byte) (*JobManifest, error) {
	var j JobManifest
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return nil, &ManifestError{Field: "job", Reason: "does not decode: " + err.Error()}
	}
	if !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		return nil, &ManifestError{Field: "job", Reason: "trailing data after the job"}
	}
	if err := checkJobLimits(payload); err != nil {
		return nil, err
	}
	if err := refuseNullHealth(payload); err != nil {
		return nil, err
	}
	return &j, nil
}

// jobLimitFields are the JSON names of a job's limits.
var jobLimitFields = []string{"completions", "parallelism", "backoff_limit", "active_deadline_seconds"}

// jobServiceOnly are the JSON names of the service-only fields the embedded
// manifest carries, with why a job takes none.
var jobServiceOnly = map[string]string{
	"scale":   "is a service field: a job runs its completions under its parallelism",
	"rollout": "is a service field: a job is not rolled out",
}

// checkJobLimits walks the payload's top-level object key by key. A limit
// decodes into a pointer, so an explicit null would read as the field
// omitted and take its default: it is refused naming the field. The struct
// decoder matches a key to a field case-insensitively and keeps the last of
// repeated keys, so a limit is matched the same way here and a limit given
// more than once, in any spelling, is refused too. A service-only key
// (scale or rollout), matched the same way, is refused whatever its value:
// an explicit null decodes as the field omitted, so only the key shows it.
func checkJobLimits(payload []byte) error {
	dec := json.NewDecoder(bytes.NewReader(payload))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return &ManifestError{Field: "job", Reason: "is not a JSON object"}
	}
	seen := make(map[string]bool, len(jobLimitFields))
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return &ManifestError{Field: "job", Reason: "does not decode: " + err.Error()}
		}
		key, _ := tok.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return &ManifestError{Field: "job", Reason: "does not decode: " + err.Error()}
		}
		for f, reason := range jobServiceOnly {
			if strings.EqualFold(key, f) {
				return &ManifestError{Field: f, Reason: reason}
			}
		}
		field := ""
		for _, f := range jobLimitFields {
			if strings.EqualFold(key, f) {
				field = f
				break
			}
		}
		if field == "" {
			continue
		}
		if seen[field] {
			return &ManifestError{Field: field, Reason: "is given more than once"}
		}
		seen[field] = true
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return &ManifestError{Field: field, Reason: "is null; omit it for the default"}
		}
	}
	return nil
}

// Job is the stored record of a deployed job.
type Job struct {
	Tenant string `json:"tenant"`
	Name   string `json:"name"`
	// Signed is the job manifest as signed; Manifest is its decoded payload.
	Signed   SignedJob   `json:"signed"`
	Manifest JobManifest `json:"-"`
	// Generation names the deployment: a run is bound to the generation it
	// began under, so one left by an undeploy is never resumed against a
	// job deployed again under the same name.
	Generation string `json:"generation"`
	// Runs counts the runs opened under Generation; the next run's ID is
	// runID(Generation, Runs+1), so a job deployed again under the same
	// name starts at sequence one without meeting the runs an undeploy
	// left behind.
	Runs int64 `json:"runs"`
	// Grants holds, per kind, the reference the grant returned for the
	// job's unit; UndeployJob revokes them. A job takes no name grant: it
	// declares no ports and is never registered.
	Grants map[GrantKind]string `json:"grants,omitempty"`
	// SchedulerJob is the ID of the scheduler job that starts the job's
	// runs; UndeployJob deletes it.
	SchedulerJob uint64    `json:"scheduler_job,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// runPhase is where a run is: running until its completions succeed, its
// backoff limit is spent or its deadline passes.
type runPhase string

const (
	runRunning   runPhase = "running"
	runSucceeded runPhase = "succeeded"
	runFailed    runPhase = "failed"
)

// done reports whether the run has concluded.
func (p runPhase) done() bool { return p == runSucceeded || p == runFailed }

// instancePhase is where one instance of a run is.
type instancePhase string

const (
	// instancePlaced: placed on Node, not yet launched there.
	instancePlaced instancePhase = "placed"
	// instanceRunning: launched on Node.
	instanceRunning instancePhase = "running"
	// instanceSucceeded: exited zero.
	instanceSucceeded instancePhase = "succeeded"
	// instanceFailed: exited non-zero, or could not be launched.
	instanceFailed instancePhase = "failed"
)

// done reports whether the instance has exited.
func (p instancePhase) done() bool { return p == instanceSucceeded || p == instanceFailed }

// JobInstance is one attempt at one completion of a run.
type JobInstance struct {
	// ID is the instance's workload id, the one it is placed under.
	ID string `json:"id"`
	// Index is the completion it works toward, 0 to Completions-1;
	// Attempt counts the instances that worked toward it, from 0.
	Index   int           `json:"index"`
	Attempt int           `json:"attempt"`
	Node    string        `json:"node,omitempty"`
	Phase   instancePhase `json:"phase"`
	// ExitCode is the instance's exit status once it has exited.
	ExitCode *int   `json:"exit_code,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// Lost marks an instance that failed because its node was lost while it
	// ran; the node halts it and clears the mark if it returns.
	Lost       bool       `json:"lost,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// JobRun is the stored record of one run of a job.
type JobRun struct {
	Tenant string `json:"tenant"`
	Name   string `json:"name"`
	// ID names the run within the job: runID of its generation and its
	// sequence within that generation.
	ID string `json:"id"`
	// Generation is the job's generation the run began under.
	Generation string   `json:"generation"`
	Phase      runPhase `json:"phase"`
	// Succeeded and Failed count the instances that exited zero and those
	// that failed.
	Succeeded  int           `json:"succeeded"`
	Failed     int           `json:"failed"`
	Instances  []JobInstance `json:"instances,omitempty"`
	Reason     string        `json:"reason,omitempty"`
	StartedAt  time.Time     `json:"started_at"`
	FinishedAt *time.Time    `json:"finished_at,omitempty"`
}

// runID names the seq'th run of a job's deployment generation gen. The
// generation is part of the run's identity, so the run records an undeploy
// leaves behind never take the IDs of a later deployment's runs (#3724).
func runID(gen string, seq int64) string { return fmt.Sprintf("%s-%010d", gen, seq) }

// runIDOf reports whether id names a run of generation gen: exactly the
// form runID writes, the generation, a dash and the zero-padded sequence
// digits, so a run of generation "a-b" is never taken as one of "a".
func runIDOf(id, gen string) bool {
	if gen == "" || !strings.HasPrefix(id, gen+"-") {
		return false
	}
	seq := id[len(gen)+1:]
	if seq == "" {
		return false
	}
	for _, c := range seq {
		if c < '0' || c > '9' {
			return false
		}
	}
	n, err := strconv.ParseInt(seq, 10, 64)
	return err == nil && runID(gen, n) == id
}
