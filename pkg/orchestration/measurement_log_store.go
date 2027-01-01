package orchestration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// MeasurementLogStore persists a node's measurement log so that a restarted
// node agent keeps the launches it measured before the restart. go-quicbaas
// keeps it in the node's launch store, apart from the Verifier's records
// (service.NewMeasurementLogStore).
type MeasurementLogStore interface {
	// LoadMeasurementLog returns the stored log, or nil when none is stored.
	LoadMeasurementLog(ctx context.Context) ([]MeasurementLogEntry, error)

	// SaveMeasurementLog replaces the stored log with entries.
	SaveMeasurementLog(ctx context.Context, entries []MeasurementLogEntry) error

	// LoadLaunchBindings returns the stored launch bindings (the ID of each
	// running measured container to "<hex Chain of its launch's log
	// entry>@<launching tenant>"), or nil when none are stored. A binding
	// stored by an older version carries no tenant; it is dropped and the
	// container's attestation is refused.
	LoadLaunchBindings(ctx context.Context) (map[string]string, error)

	// SaveLaunchBindings replaces the stored launch bindings.
	SaveLaunchBindings(ctx context.Context, bindings map[string]string) error
}

// WithMeasurementLogStore persists the node measurement log in store. The
// log is written after every measured launch and before the launch returns;
// a failed write refuses the launch. The stored log is restored on the
// first measured launch only if it still replays to the PCR values the TPM
// holds: a log from an earlier boot (the PCRs were reset) or one left
// behind by a failed write is dropped. After a reset the log starts again
// from a zero anchor; a dropped log whose register is not at reset means
// measured launches are refused until the next boot.
func WithMeasurementLogStore(store MeasurementLogStore) TPMAttestingOption {
	return func(r *TPMAttestingRuntime) { r.logStore = store }
}

// readRegister reads the current value of the PCR at pcr in bank.
func (r *TPMAttestingRuntime) readRegister(pcr int, bank string) ([]byte, error) {
	banks, err := r.tpm.ReadPCRs([]uint{uint(pcr)})
	if err != nil {
		return nil, err
	}
	values, err := flattenPCRBanks(banks, bank)
	if err != nil {
		return nil, err
	}
	value, ok := values[uint32(pcr)]
	if !ok {
		return nil, &PCRBankUnavailableError{Requested: bank}
	}
	return value, nil
}

// restoreMeasurementLog adopts the stored log once, if it replays to the
// TPM's current PCR values, and with it the stored launch bindings, so a
// container launched before a restart is attested with the configuration it
// was launched with. A load error, or a TPM read error while checking the
// replay, is returned and retried by the next call; only a log that does not
// verify or replay is dropped with its bindings (their containers belong to
// an earlier boot).
func (r *TPMAttestingRuntime) restoreMeasurementLog(ctx context.Context) error {
	if r.logStore == nil {
		return nil
	}
	r.logRestore.Lock()
	defer r.logRestore.Unlock()
	if r.logLoaded {
		return nil
	}
	entries, err := r.logStore.LoadMeasurementLog(ctx)
	if err != nil {
		return fmt.Errorf("load the measurement log: %w", err)
	}
	bindings, err := r.logStore.LoadLaunchBindings(ctx)
	if err != nil {
		return fmt.Errorf("load the launch bindings: %w", err)
	}
	if len(entries) > 0 {
		reason := r.replaysCurrentPCRs(entries)
		var readErr *pcrReadError
		if errors.As(reason, &readErr) {
			// The TPM could not be read: the log is not judged, and
			// the next call retries the restore.
			return fmt.Errorf("restore the measurement log: %w", reason)
		}
		switch {
		case reason != nil:
			r.logger.Warnf("measured launch: stored measurement log dropped (%v); measured launches are refused until the launch register is at its reset value", reason)
		case !r.log.adopt(entries):
			r.logger.Warnf("measured launch: stored measurement log not restored: the node log already holds entries")
		default:
			r.adoptLaunchBindings(bindings)
		}
	}
	r.logLoaded = true
	return nil
}

// adoptLaunchBindings adds the restored bindings; a binding this runtime
// already holds is kept.
// launchBinding is a measured container's launch: the hex Chain of its log
// entry and the tenant that launched it.
type launchBinding struct {
	Chain  string
	Tenant string
}

// launchBindingSep separates the Chain from the tenant in a stored binding.
// The Chain is hex, so the first separator ends it.
const launchBindingSep = "@"

// encode returns the stored form of b.
func (b launchBinding) encode() string {
	return b.Chain + launchBindingSep + b.Tenant
}

// decodeLaunchBinding parses a stored binding. A value stored by an older
// version carries no tenant; it is not a binding, so the container's
// attestation is refused (fail safe).
func decodeLaunchBinding(v string) (launchBinding, bool) {
	chain, tenant, ok := strings.Cut(v, launchBindingSep)
	if !ok || chain == "" || tenant == "" {
		return launchBinding{}, false
	}
	return launchBinding{Chain: chain, Tenant: tenant}, true
}

// launchTenant returns the tenant a measured launch or attest acts for: the
// authenticated tenant bound to ctx, else the orchestration tenant, else the
// system tenant (an in-process caller with no tenant, as StorageTenant).
func launchTenant(ctx context.Context) string {
	if tenantID, err := tenantctx.FromContext(ctx, "TPMAttestingRuntime"); err == nil && tenantID != "" {
		return tenantID
	}
	return StorageTenant(ctx)
}

func (r *TPMAttestingRuntime) adoptLaunchBindings(bindings map[string]string) {
	if len(bindings) == 0 {
		return
	}
	r.launchedMu.Lock()
	defer r.launchedMu.Unlock()
	if r.launched == nil {
		r.launched = make(map[string]launchBinding, len(bindings))
	}
	for id, stored := range bindings {
		binding, ok := decodeLaunchBinding(stored)
		if !ok || id == "" {
			continue
		}
		if _, held := r.launched[id]; !held {
			r.launched[id] = binding
		}
	}
}

// saveLaunchBindings writes every launch binding this runtime holds. It
// writes nothing until the stored bindings are restored, so a save never
// drops the bindings of containers launched before a restart. Saves are
// serialized and each snapshots inside the lock.
func (r *TPMAttestingRuntime) saveLaunchBindings(ctx context.Context) error {
	if r.logStore == nil {
		return nil
	}
	r.logRestore.Lock()
	loaded := r.logLoaded
	r.logRestore.Unlock()
	if !loaded {
		return fmt.Errorf("save the launch bindings: the stored bindings are not restored yet")
	}
	r.bindSave.Lock()
	defer r.bindSave.Unlock()
	r.launchedMu.Lock()
	snapshot := make(map[string]string, len(r.launched))
	for id, binding := range r.launched {
		snapshot[id] = binding.encode()
	}
	r.launchedMu.Unlock()
	if err := r.logStore.SaveLaunchBindings(ctx, snapshot); err != nil {
		return fmt.Errorf("save the launch bindings: %w", err)
	}
	return nil
}

// replaysCurrentPCRs returns nil when entries verify and replay, register
// by register, to the values the TPM holds now.
func (r *TPMAttestingRuntime) replaysCurrentPCRs(entries []MeasurementLogEntry) error {
	if err := VerifyMeasurementLog(entries); err != nil {
		return err
	}
	type register struct {
		pcr  int
		bank string
	}
	seen := map[register]bool{}
	for i := range entries {
		reg := register{entries[i].PCR, entries[i].Bank}
		if seen[reg] {
			continue
		}
		seen[reg] = true
		want, err := ReplayMeasurementLog(entries, reg.pcr, reg.bank)
		if err != nil {
			return err
		}
		got, err := r.readRegister(reg.pcr, reg.bank)
		if err != nil {
			return &pcrReadError{PCR: reg.pcr, Bank: reg.bank, Err: err}
		}
		if !bytes.Equal(want, got) {
			return fmt.Errorf("PCR %d (%s) does not replay: a reboot or an unsaved launch", reg.pcr, reg.bank)
		}
	}
	return nil
}

// pcrReadError is a failure to read a register while checking a stored log:
// the log is not judged by it, so restoreMeasurementLog keeps the log and
// retries rather than dropping it.
type pcrReadError struct {
	PCR  int
	Bank string
	Err  error
}

func (e *pcrReadError) Error() string {
	return fmt.Sprintf("read PCR %d (%s): %v", e.PCR, e.Bank, e.Err)
}

func (e *pcrReadError) Unwrap() error { return e.Err }

// saveMeasurementLog writes the whole log. Saves are serialized and each
// takes its snapshot inside the lock, so a later save never writes an
// older log.
func (r *TPMAttestingRuntime) saveMeasurementLog(ctx context.Context) error {
	if r.logStore == nil {
		return nil
	}
	r.logSave.Lock()
	defer r.logSave.Unlock()
	if err := r.logStore.SaveMeasurementLog(ctx, r.log.Entries()); err != nil {
		return fmt.Errorf("save the measurement log: %w", err)
	}
	return nil
}

// adopt replaces an empty log with entries, which the caller has verified.
// It reports false, and changes nothing, when the log already has entries.
func (l *MeasurementLog) adopt(entries []MeasurementLogEntry) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) > 0 {
		return false
	}
	l.entries = make([]MeasurementLogEntry, len(entries))
	for i, e := range entries {
		e.Measurement = append([]byte(nil), e.Measurement...)
		e.Base = append([]byte(nil), e.Base...)
		l.entries[i] = e
	}
	return true
}
