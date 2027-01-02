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

package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerhandlers "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/handlers"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The metadata keys SetRotationPolicy writes and the rotation scan reads.
const (
	secretRotationEnabledKey  = "rotation_enabled"
	secretRotationIntervalKey = "rotation_interval"
	secretRotationNextKey     = "rotation_next"
	secretRotationLastKey     = "rotation_last"
	secretRotationReasonKey   = "rotation_reason"
	secretRotationScheduled   = "scheduled"
	secretRotationRetainKey   = "rotation_retain_versions"
)

// defaultRotationRetainVersions is how many versions a scheduled rotation
// keeps besides the current one when the policy names no retention.
const defaultRotationRetainVersions = 9

// rotationKeep is how many versions a rotated secret keeps: the current
// version plus the policy's rotation_retain_versions older ones.
func rotationKeep(metadata map[string]string) int {
	retain, err := strconv.Atoi(metadata[secretRotationRetainKey])
	if err != nil || retain <= 0 {
		retain = defaultRotationRetainVersions
	}
	return retain + 1
}

// rotationPolicyEnabled reports whether metadata carries an enabled rotation
// policy. It is the one reading of rotation_enabled: the scan rotates exactly
// the policies a policy edit treats as enabled.
func rotationPolicyEnabled(metadata map[string]string) bool {
	enabled, err := strconv.ParseBool(metadata[secretRotationEnabledKey])
	return err == nil && enabled
}

// rotationDeadlineToKeep is the deadline an enabled policy whose caller
// named none is written with. When the stored policy is already enabled at
// interval with a readable deadline, that deadline is kept, so an edit that
// changes only retention never moves the next rotation; otherwise the first
// deadline is one interval from now.
func rotationDeadlineToKeep(metadata map[string]string, interval time.Duration) time.Time {
	if rotationPolicyEnabled(metadata) {
		if stored, err := time.ParseDuration(metadata[secretRotationIntervalKey]); err == nil && stored == interval {
			if next, err := time.Parse(time.RFC3339Nano, metadata[secretRotationNextKey]); err == nil && !next.IsZero() {
				return next.UTC()
			}
		}
	}
	return time.Now().UTC().Add(interval)
}

// secretsVersionPruner is the Manager surface a rotation uses to bound the
// versions each scheduled rotation adds.
type secretsVersionPruner interface {
	PruneVersionsIfCurrent(ctx context.Context, path string, expected secrets.ReadVersion, keep int) (int, error)
}

// SecretsRotationScanError is returned when the secrets rotation scan cannot
// list the secrets it has to check.
type SecretsRotationScanError struct {
	Cause error
}

func (e *SecretsRotationScanError) Error() string {
	return fmt.Sprintf("secrets rotation scan: list secrets: %v", e.Cause)
}

func (e *SecretsRotationScanError) Unwrap() error { return e.Cause }

// SecretRotationIntervalError is the failure of a due rotation policy whose
// interval cannot schedule a next rotation.
type SecretRotationIntervalError struct {
	Path     string
	Interval string
}

func (e *SecretRotationIntervalError) Error() string {
	return fmt.Sprintf("secret %s: rotation interval %q is not a positive duration", e.Path, e.Interval)
}

// secretRotationLambdaKey is the metadata key a rotation policy stored
// before rotation_lambda was refused keeps its custom function in.
const secretRotationLambdaKey = "rotation_lambda"

// SecretRotationLambdaError reports a stored rotation policy that names a
// custom rotation function. Scheduled rotation runs none, so the policy is
// refused, and nothing is written, until an operator replaces it.
type SecretRotationLambdaError struct {
	Path   string
	Lambda string
}

func (e *SecretRotationLambdaError) Error() string {
	return fmt.Sprintf("secret %s: rotation policy names rotation_lambda %q, which scheduled rotation does not run; replace the policy", e.Path, e.Lambda)
}

// SecretRotationNoSpecError refuses a rotation, or an enabled rotation
// policy, for a secret that records no way to make a replacement value: a
// secret with no SecretSpec, one whose spec metadata is malformed, or one
// with no value field. A rotation that kept the old value would report a
// rotation that did not happen.
type SecretRotationNoSpecError struct {
	Path  string
	Cause error
}

func (e *SecretRotationNoSpecError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("secret %s: no recorded secret spec to make a rotated value: %v", e.Path, e.Cause)
	}
	return fmt.Sprintf("secret %s: no recorded secret spec to make a rotated value", e.Path)
}

func (e *SecretRotationNoSpecError) Unwrap() error { return e.Cause }

// secretValueFields are the fields a secret keeps its value in: the one a
// stored secret writes and the one EnsureSecret writes.
var secretValueFields = []string{"data", secrets.EnsureSecretDataKey}

// rotatedSecretData makes the replacement value of a secret from the
// SecretSpec its metadata records. It returns a copy of data whose value
// field holds a freshly generated value; every other field is kept.
func rotatedSecretData(path string, data map[string][]byte, metadata map[string]string) (map[string][]byte, error) {
	spec, field, err := secretRotationSpec(path, data, metadata)
	if err != nil {
		return nil, err
	}
	fresh, err := spec.Generate()
	if err != nil {
		return nil, &SecretRotationNoSpecError{Path: path, Cause: err}
	}
	next := make(map[string][]byte, len(data))
	for k, v := range data {
		next[k] = v
	}
	next[field] = fresh
	return next, nil
}

// secretRotationSpec returns the SecretSpec a secret's metadata records and
// the data field its value is in, without generating a value. The recorded
// spec is validated, so a spec_length above secrets.MaxSpecLength is refused
// before anything is allocated from it.
func secretRotationSpec(path string, data map[string][]byte, metadata map[string]string) (*secrets.SecretSpec, string, error) {
	spec, err := secrets.RecordedSpec(metadata)
	if err != nil {
		return nil, "", &SecretRotationNoSpecError{Path: path, Cause: err}
	}
	if spec == nil {
		return nil, "", &SecretRotationNoSpecError{Path: path}
	}
	if err := spec.ValidateForRotation(); err != nil {
		return nil, "", &SecretRotationNoSpecError{Path: path, Cause: err}
	}
	for _, f := range secretValueFields {
		if _, ok := data[f]; ok {
			return spec, f, nil
		}
	}
	return nil, "", &SecretRotationNoSpecError{Path: path, Cause: stderrors.New("the secret has no value field")}
}

// registerSecretsRotation registers the secrets rotation handler and its
// system job, so a cluster performs each due rotation exactly once.
func registerSecretsRotation(engine *scheduler.SchedulerEngine, s *secretsService, interval time.Duration) error {
	job, err := schedulerhandlers.SecretsRotationJob(interval)
	if err != nil {
		return err
	}
	handler := schedulerhandlers.NewSecretsRotationHandler(s)
	if err := engine.RegisterHandler(handler.Name(), handler.Handler()); err != nil {
		return err
	}
	return engine.RegisterSystemJob(job)
}

// RotateDueSecrets performs every rotation policy whose next rotation has
// passed, across all tenants. A performed rotation writes the secret's
// current value as a new version (encrypted afresh by the backend), records
// rotation_reason=scheduled and rotation_last, and advances rotation_next by
// the policy's interval. A secret that cannot be read (deleted or disabled)
// is not rotated. A failed rotation stays due and is retried by the next scan.
func (s *secretsService) RotateDueSecrets(ctx context.Context) (*schedulerhandlers.SecretsRotationResult, error) {
	sysCtx := auth.NewSystemContext(ctx)

	paths, err := s.secretsManager.List(sysCtx, "")
	if err != nil {
		return nil, &SecretsRotationScanError{Cause: err}
	}

	now := time.Now().UTC()
	result := &schedulerhandlers.SecretsRotationResult{}
	for _, path := range paths {
		tenantCtx := secretsRotationWriteContext(sysCtx, path)
		data, metadata, lifetime, err := s.readSecretForWrite(tenantCtx, path)
		if err != nil {
			// A secret deleted since the list is not due. Any other
			// failure leaves its rotation unknown: count it and say which.
			if stderrors.Is(err, secrets.ErrSecretNotFound) || stderrors.Is(err, secrets.ErrSecretDeleted) {
				continue
			}
			result.Unreadable++
			if s.logger != nil {
				s.logger.WithFields(map[string]interface{}{
					"secret_id": path,
					"error":     err.Error(),
				}).Warn("Scheduled secret rotation could not read the secret")
			}
			continue
		}
		// A disabled secret is not rotated: GetSecret refuses it, and
		// the scan reads beneath that check.
		if metadata["status"] == string(SecretStatusDisabled) {
			continue
		}
		if !secretRotationDue(metadata, now) {
			continue
		}
		result.Due++
		if err := s.rotateDueSecret(tenantCtx, path, data, metadata, lifetime, now); err != nil {
			// A concurrent update, disable or delete won the race: the
			// secret as read is no longer current, so this is not a
			// failure. The next scan re-reads it.
			if stderrors.Is(err, secrets.ErrWriteConflict) {
				result.Skipped++
				if s.logger != nil {
					s.logger.WithFields(map[string]interface{}{
						"secret_id": path,
					}).Info("Scheduled secret rotation skipped: a concurrent write moved the secret")
				}
				continue
			}
			result.Failed++
			if s.logger != nil {
				s.logger.WithFields(map[string]interface{}{
					"secret_id": path,
					"error":     err.Error(),
				}).Warn("Scheduled secret rotation failed")
			}
			continue
		}
		result.Rotated++
	}
	return result, nil
}

// secretRotationDue reports whether metadata carries an enabled rotation
// policy whose next rotation is at or before now.
func secretRotationDue(metadata map[string]string, now time.Time) bool {
	if !rotationPolicyEnabled(metadata) {
		return false
	}
	next, err := time.Parse(time.RFC3339Nano, metadata[secretRotationNextKey])
	if err != nil || next.IsZero() {
		// An enabled policy with no deadline (one set before the service
		// scheduled the first) is due: the rotation schedules the next.
		return true
	}
	return !next.After(now)
}

// secretsRotationWriteContext is the context a scheduled rotation reads and
// writes a secret under: the tenant that owns the scoped path, as that tenant's own
// RotateSecret would, or the system tenant for an unscoped path.
func secretsRotationWriteContext(sysCtx context.Context, scopedPath string) context.Context {
	rest, ok := strings.CutPrefix(scopedPath, secretsTenantPrefix)
	if !ok {
		return tenantctx.WithSystem(sysCtx)
	}
	tenantID, _, ok := strings.Cut(rest, secretsTenantSeparator)
	if !ok || tenantID == "" {
		return tenantctx.WithSystem(sysCtx)
	}
	return tenantctx.WithTenant(sysCtx, tenantID)
}

// nextSecretRotation is the rotation after one performed at now: the policy's
// next rotation advanced by whole intervals until it is in the future, so a
// scan that missed several periods rotates once and keeps the cadence.
func nextSecretRotation(previous time.Time, interval time.Duration, now time.Time) time.Time {
	if previous.IsZero() {
		// No deadline was ever scheduled: the cadence starts now.
		return now.Add(interval)
	}
	next := previous.Add(interval)
	if !next.After(now) {
		missed := now.Sub(previous) / interval
		next = previous.Add((missed + 1) * interval)
	}
	return next
}

// rotateDueSecret rotates the secret at path as the scan read it: data and
// metadata, under lifetime, the path's lifetime read before them.
func (s *secretsService) rotateDueSecret(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, lifetime string, now time.Time) error {
	if secretExpired(metadata, now) {
		return nil // no reader can get the secret: a new value serves nobody
	}
	interval, err := time.ParseDuration(metadata[secretRotationIntervalKey])
	if err != nil || interval <= 0 {
		return &SecretRotationIntervalError{Path: path, Interval: metadata[secretRotationIntervalKey]}
	}
	// A policy stored before rotation_lambda was refused names an external
	// function the consumer's copy of the credential depends on. The scan
	// runs no such function, so it writes nothing and reports the policy as
	// failed until an operator replaces it.
	if fn := metadata[secretRotationLambdaKey]; fn != "" {
		return &SecretRotationLambdaError{Path: path, Lambda: fn}
	}
	read, err := strconv.Atoi(metadata[secretVersionKey])
	if err != nil || read <= 0 {
		return &SecretVersionNotReportedError{Operation: "rotation read", SecretID: path}
	}
	storer, ok := s.secretsManager.(secretsConditionalStorer)
	if !ok {
		return &SecretVersionNotReportedError{Operation: "rotation write", SecretID: path}
	}
	// Deadlines keep full precision: an interval below a second advances
	// by itself, not by whole seconds.
	previous, _ := time.Parse(time.RFC3339Nano, metadata[secretRotationNextKey])

	newMetadata := make(map[string]string, len(metadata)+2)
	for k, v := range metadata {
		newMetadata[k] = v
	}
	delete(newMetadata, secretVersionKey)
	newMetadata[secretRotationReasonKey] = secretRotationScheduled
	newMetadata[secretRotationLastKey] = now.Format(time.RFC3339Nano)
	newMetadata[secretRotationNextKey] = nextSecretRotation(previous, interval, now).Format(time.RFC3339Nano)

	// The write holds only while the secret is still at the version this
	// scan read: an update, a policy change, a delete or a destroy and
	// recreation that lands between the read and the write wins, and the
	// rotation stores nothing.
	expected := secrets.ReadVersion{Version: read, Data: data, Metadata: metadata, Lifetime: lifetime}
	// A rotation writes a new value, made by the SecretSpec the secret
	// records; the old value stays only as a retained version. A secret
	// with no recorded spec is refused, and nothing is written.
	rotated, err := rotatedSecretData(path, data, metadata)
	if err != nil {
		return err
	}
	newVersion, err := storer.StoreVersionIfCurrent(ctx, path, expected, rotated, newMetadata)
	if err != nil {
		return err
	}
	if s.metrics != nil {
		s.metrics.secretsRotatedTotal.Inc()
	}
	// Every interval adds a version, so the rotation bounds what it adds.
	// The prune follows the rotation's own write only: when another write
	// has landed since, that writer's version and retention stand, and the
	// rotation prunes nothing. The write already holds, so a failed prune
	// is logged and the next rotation retries it.
	s.pruneAfterRotation(ctx, path, secrets.ReadVersion{Version: newVersion, Data: rotated, Metadata: newMetadata, Lifetime: lifetime})
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id":     path,
			"new_version":   newVersion,
			"rotation_next": newMetadata[secretRotationNextKey],
		}).Info("Secret rotated by its rotation policy")
	}
	return nil
}

// pruneAfterRotation prunes a rotated secret to its retention, only while
// the version the rotation wrote is still the current one, and with the
// retention that version carries.
func (s *secretsService) pruneAfterRotation(ctx context.Context, path string, written secrets.ReadVersion) {
	pruner, ok := s.secretsManager.(secretsVersionPruner)
	if !ok {
		return
	}
	// The prune carries the record the rotation wrote (its version, data
	// and metadata, so another lifetime does not match) and that record's
	// retention into the backend, which checks the record within the
	// prune's own guarded mutation: when another write (a policy change on
	// another node) has landed, that writer's version and retention stand,
	// and the rotation prunes nothing.
	_, perr := pruner.PruneVersionsIfCurrent(ctx, path, written, rotationKeep(written.Metadata))
	switch {
	case perr == nil, stderrors.Is(perr, secrets.ErrPruneUnsupported):
	case stderrors.Is(perr, secrets.ErrWriteConflict):
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"secret_id":       path,
				"rotated_version": written.Version,
			}).Debug("Rotated secret was written again before its prune; the prune is skipped")
		}
	default:
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"secret_id": path,
				"error":     perr.Error(),
			}).Warn("Rotated secret's old versions not pruned")
		}
	}
}

// secretsLifetimeReader is the secrets manager's report of a path's lifetime
// (secrets.Manager.CurrentLifetime).
type secretsLifetimeReader interface {
	CurrentLifetime(ctx context.Context, path string) (string, error)
}

// readSecretForWrite reads path as a conditional writer acts on it: the
// path's lifetime first, then the record. The write carries both, so a
// destroy and recreation that lands after the lifetime read refuses it,
// even when the recreation reaches the same version with the same data and
// metadata. A manager that names no lifetimes reports "".
func (s *secretsService) readSecretForWrite(ctx context.Context, path string) (map[string][]byte, map[string]string, string, error) {
	var lifetime string
	if reader, ok := s.secretsManager.(secretsLifetimeReader); ok {
		l, err := reader.CurrentLifetime(ctx, path)
		if err != nil {
			return nil, nil, "", err
		}
		lifetime = l
	}
	data, metadata, err := s.secretsManager.Get(ctx, path)
	if err != nil {
		return nil, nil, "", err
	}
	return data, metadata, lifetime, nil
}

// secretsConditionalStorer is the secrets manager's write conditional on
// the version it supersedes (secrets.Manager.StoreVersionIfCurrent).
type secretsConditionalStorer interface {
	StoreVersionIfCurrent(ctx context.Context, path string, expected secrets.ReadVersion, data map[string][]byte, metadata map[string]string) (int, error)
}
