// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// An account's turn admission (account_ledger_admission.go) is renewed by
// the node whose turn holds it. When that node is killed the record expires
// and, unless the turn's consumption reached the ledger, it stays: the
// session's next turn is refused until the record is gone. The operator
// command over this file lists such records and clears a named one, so a
// killed node never needs a manual store delete.
//
// "The holding node is gone" is decided from two facts, and both must hold:
//   - the record has expired: its holder stopped renewing it;
//   - the holder's node incarnation has no live presence record. Every node
//     writes one (nodePresenceKeyspace) on each maintenance sweep, naming the
//     random incarnation it started with; a node restarted under the same name
//     has a new incarnation, so the admission of the killed one is still
//     orphaned.
//
// Anything that cannot be decided — an unreadable record or presence, a
// missing operator — refuses the clear.

// nodePresenceKeyspace holds one record per control-plane node: the node's
// current incarnation and when its presence expires.
const nodePresenceKeyspace = "orch/nodelive/"

// incarnationSeparator joins a node's name and incarnation in an admission
// holder: node + "#" + incarnation + "/" + turnID.
const incarnationSeparator = "#"

var (
	// ErrTurnAdmissionHolderLive is the refusal to clear an admission whose
	// holding node is still live.
	ErrTurnAdmissionHolderLive = errors.New("turn admission holder is live")

	// ErrTurnAdmissionNotFound is a named admission that does not exist.
	ErrTurnAdmissionNotFound = errors.New("turn admission not found")

	// ErrTurnAdmissionOperatorRequired refuses a list or a clear no
	// authenticated operator asked for: a clear's audit event must name one,
	// and a list shows accounts, sessions and holders.
	ErrTurnAdmissionOperatorRequired = errors.New("listing or clearing turn admissions needs an authenticated operator")

	// ErrTurnAdmissionAuditUnavailable refuses a clear whose audit event
	// cannot be recorded before the admission is deleted.
	ErrTurnAdmissionAuditUnavailable = errors.New("turn admission clear cannot be audited")

	// ErrTurnAdmissionsUnsupported is a service whose ledger keeps no turn
	// admissions.
	ErrTurnAdmissionsUnsupported = errors.New("turn admissions are not kept by this ledger")
)

// TurnAdmissionHolderLiveError refuses to clear an admission whose holder
// still renews it or whose node incarnation is still present.
type TurnAdmissionHolderLiveError struct {
	TenantID  string
	AccountID string
	SessionID string
	Node      string
	Reason    string
}

func (e *TurnAdmissionHolderLiveError) Error() string {
	return fmt.Sprintf("%s: admission of session %s on account %s/%s is held by node %q (%s)",
		ErrTurnAdmissionHolderLive.Error(), e.SessionID, e.TenantID, e.AccountID, e.Node, e.Reason)
}

func (e *TurnAdmissionHolderLiveError) Unwrap() error { return ErrTurnAdmissionHolderLive }

// TurnAdmissionNotFoundError is a named admission that does not exist, or
// belongs to a tenant the caller is not.
type TurnAdmissionNotFoundError struct {
	TenantID  string
	AccountID string
	SessionID string
}

func (e *TurnAdmissionNotFoundError) Error() string {
	return fmt.Sprintf("%s: session %s on account %s/%s",
		ErrTurnAdmissionNotFound.Error(), e.SessionID, e.TenantID, e.AccountID)
}

func (e *TurnAdmissionNotFoundError) Unwrap() error { return ErrTurnAdmissionNotFound }

// OrphanedTurnAdmission is one admission record whose holding node is gone.
type OrphanedTurnAdmission struct {
	TenantID   string
	AccountID  string
	SessionID  string
	Holder     string
	Node       string
	TurnID     string
	AdmittedAt time.Time
	ExpiresAt  time.Time
	// Unrecorded is set when the turn had marked consumption it could not
	// record; HoldsEntry when that consumption is kept in the record and is
	// recorded to the ledger before the record is cleared.
	Unrecorded bool
	HoldsEntry bool
}

// TurnAdmissionOrphanService is the operator command over admissions held by
// killed nodes.
type TurnAdmissionOrphanService interface {
	// ListOrphanedTurnAdmissions lists tenantID's admissions whose holding
	// node is gone; a non-empty accountID narrows it to one account.
	ListOrphanedTurnAdmissions(ctx context.Context, tenantID, accountID string) ([]OrphanedTurnAdmission, error)

	// ClearOrphanedTurnAdmission deletes the named admission when its holding
	// node is gone, after recording an audit event naming the operator and
	// the admission. A live holder is refused with ErrTurnAdmissionHolderLive,
	// and a clear that cannot be audited with ErrTurnAdmissionAuditUnavailable.
	ClearOrphanedTurnAdmission(ctx context.Context, tenantID, accountID, sessionID string) (*OrphanedTurnAdmission, error)
}

var _ TurnAdmissionOrphanService = (*agentServiceImpl)(nil)

// TurnAdmissionOrphansFrom returns svc's orphaned-admission command, or an
// error naming the transport when svc does not provide it.
func TurnAdmissionOrphansFrom(svc AgentService, transport string) (TurnAdmissionOrphanService, error) {
	orphans, ok := svc.(TurnAdmissionOrphanService)
	if !ok || orphans == nil {
		return nil, fmt.Errorf("%s: orchestration service %T: %w", transport, svc, ErrTurnAdmissionsUnsupported)
	}
	return orphans, nil
}

// DurableStoreAuditor is a StoreAuditor that can record an event before it
// returns, and say when it could not. An action that must not happen
// unaudited records through it and is refused on its error.
type DurableStoreAuditor interface {
	StoreAuditor
	RecordStoreEventDurably(ctx context.Context, event StoreAuditEvent) error
}

// nodePresence is a node's presence record.
type nodePresence struct {
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
	// StartedAt is when the incarnation started. A holder written before
	// incarnations names none, and only a process that ran before this one
	// can have written it: an admission it holds that predates StartedAt is
	// not held by the present process.
	StartedAt time.Time `json:"started_at"`
	BeatAt    time.Time `json:"beat_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// errNodePresenceInvalid is a stored presence record that is not usable
// evidence of the node it is keyed by: it is refused, never read as "gone".
var errNodePresenceInvalid = errors.New("node presence record is invalid")

// validate refuses a record that does not name node, an incarnation, and
// heartbeat times: a decoded null or {} carries no evidence either way.
func (p nodePresence) validate(node string) error {
	switch {
	case p.Node != node:
		return fmt.Errorf("%w: names node %q, keyed by %q", errNodePresenceInvalid, p.Node, node)
	case p.Incarnation == "":
		return fmt.Errorf("%w: names no incarnation", errNodePresenceInvalid)
	case p.StartedAt.IsZero() || p.BeatAt.IsZero() || p.ExpiresAt.IsZero():
		return fmt.Errorf("%w: has no start, beat or expiry time", errNodePresenceInvalid)
	case !p.ExpiresAt.After(p.BeatAt):
		return fmt.Errorf("%w: expires before it beat", errNodePresenceInvalid)
	}
	return nil
}

// presenceContext scopes ctx to the system tenant: every node writes and
// every operator reads presence records in that one store. A tenant-routed
// store picks the store from the context (pkg/server tenantRoutingKVStore,
// which honours the IAM tenant key before this package's), so the value of
// every other key is dropped, and the caller's own tenant cannot send the
// read to a barrier store the sweep never wrote to.
func presenceContext(ctx context.Context) context.Context {
	return systemScopedContext{ctx}
}

// systemScopedContext keeps ctx's deadline and cancellation and answers the
// tenant key with the system tenant and every other key with nothing.
type systemScopedContext struct{ context.Context }

func (c systemScopedContext) Value(key any) any {
	if _, ok := key.(tenantContextKey); ok {
		return SystemTenantID
	}
	return nil
}

// newNodeIncarnation returns a random incarnation ID.
func newNodeIncarnation() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on supported platforms; a fixed
		// incarnation would only make a restarted node look like its
		// predecessor, which refuses clears rather than allowing them.
		return "unknown"
	}
	return hex.EncodeToString(b[:])
}

// admissionHolder is the holder string of a turn this node admits.
func admissionHolder(node, incarnation, turnID string) string {
	if incarnation == "" {
		return node + "/" + turnID
	}
	return node + incarnationSeparator + incarnation + "/" + turnID
}

// nodeOfHolder splits a holder into the node name and incarnation it names.
// A holder written before incarnations has none.
func nodeOfHolder(holder string) (node, incarnation string) {
	if i := strings.LastIndex(holder, "/"); i >= 0 {
		holder = holder[:i]
	}
	if i := strings.LastIndex(holder, incarnationSeparator); i >= 0 {
		return holder[:i], holder[i+1:]
	}
	return holder, ""
}

// storedTurnAdmission is one admission record as read from the store.
type storedTurnAdmission struct {
	accountID string
	key       string
	raw       []byte
	rec       turnAdmission
}

// turnAdmissionOrphanStore is the ledger side of the operator command.
type turnAdmissionOrphanStore interface {
	BeatNodePresence(ctx context.Context, node, incarnation string, startedAt, now time.Time, ttl time.Duration) error
	ReadNodePresence(ctx context.Context, node string) (nodePresence, bool, error)
	ListTurnAdmissions(ctx context.Context, tenantID, accountID string) ([]storedTurnAdmission, error)
	ReadTurnAdmission(ctx context.Context, tenantID, accountID, sessionID string) (storedTurnAdmission, bool, error)
	ClaimTurnAdmission(ctx context.Context, tenantID string, held storedTurnAdmission, operator string) (storedTurnAdmission, error)
	RestoreTurnAdmission(ctx context.Context, tenantID string, claimed, held storedTurnAdmission) error
	ClearTurnAdmission(ctx context.Context, tenantID string, held storedTurnAdmission) error
}

var _ turnAdmissionOrphanStore = (*kvConsumptionLedger)(nil)

func nodePresenceKey(node string) (string, error) {
	if err := requireSegment("node", node); err != nil {
		return "", err
	}
	return nodePresenceKeyspace + node, nil
}

// BeatNodePresence writes node's presence record for incarnation, started
// at startedAt and live until now+ttl. Only the node writes its own key, and
// every node writes it to the system tenant's store (presenceContext).
func (l *kvConsumptionLedger) BeatNodePresence(ctx context.Context, node, incarnation string, startedAt, now time.Time, ttl time.Duration) error {
	if l.kv == nil {
		return &ConsumptionInvalidError{Field: "store", Message: "kv store must not be nil"}
	}
	if ttl <= 0 {
		return &ConsumptionInvalidError{Field: "ttl", Message: "presence ttl must be positive"}
	}
	key, err := nodePresenceKey(node)
	if err != nil {
		return err
	}
	presence := nodePresence{
		Node:        node,
		Incarnation: incarnation,
		StartedAt:   startedAt.UTC(),
		BeatAt:      now.UTC(),
		ExpiresAt:   now.Add(ttl).UTC(),
	}
	if err := presence.validate(node); err != nil {
		return fmt.Errorf("write node presence %s: %w", key, err)
	}
	raw, err := json.Marshal(presence)
	if err != nil {
		return fmt.Errorf("encode node presence %s: %w", key, err)
	}
	if err := l.kv.Put(presenceContext(ctx), key, raw); err != nil {
		return fmt.Errorf("write node presence %s: %w", key, err)
	}
	return nil
}

// ReadNodePresence returns node's presence record and whether one exists,
// read from the system tenant's store the node wrote it to. A record that is
// not usable evidence of node (nodePresence.validate) is an error.
func (l *kvConsumptionLedger) ReadNodePresence(ctx context.Context, node string) (nodePresence, bool, error) {
	if l.kv == nil {
		return nodePresence{}, false, &ConsumptionInvalidError{Field: "store", Message: "kv store must not be nil"}
	}
	key, err := nodePresenceKey(node)
	if err != nil {
		return nodePresence{}, false, err
	}
	raw, err := l.kv.Get(presenceContext(ctx), key)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return nodePresence{}, false, nil
		}
		return nodePresence{}, false, fmt.Errorf("read node presence %s: %w", key, err)
	}
	if raw == nil {
		// A store that answers a missing key with no value and no error.
		return nodePresence{}, false, nil
	}
	var p nodePresence
	if err := json.Unmarshal(raw, &p); err != nil {
		return nodePresence{}, false, fmt.Errorf("decode node presence %s: %w", key, err)
	}
	if err := p.validate(node); err != nil {
		return nodePresence{}, false, fmt.Errorf("read node presence %s: %w", key, err)
	}
	return p, true, nil
}

// ListTurnAdmissions reads tenantID's admission records, of one account
// when accountID is set. A record that cannot be decoded fails the call.
func (l *kvConsumptionLedger) ListTurnAdmissions(ctx context.Context, tenantID, accountID string) ([]storedTurnAdmission, error) {
	if l.kv == nil {
		return nil, &ConsumptionInvalidError{Field: "store", Message: "kv store must not be nil"}
	}
	if err := requireSegment("tenant_id", tenantID); err != nil {
		return nil, err
	}
	prefix := turnAdmissionKeyspace + tenantID + keySeparator
	if accountID != "" {
		p, err := l.turnAdmissionPrefix(tenantID, accountID)
		if err != nil {
			return nil, err
		}
		prefix = p
	}
	var out []storedTurnAdmission
	err := l.kv.Scan(ctx, prefix, func(key string, value []byte) error {
		rest := strings.TrimPrefix(key, turnAdmissionKeyspace+tenantID+keySeparator)
		parts := strings.Split(rest, keySeparator)
		if len(parts) != 2 {
			return fmt.Errorf("turn admission key %s: want tenant/account/session", key)
		}
		rec, err := decodeTurnAdmission(key, value)
		if err != nil {
			return err
		}
		out = append(out, storedTurnAdmission{
			accountID: parts[0],
			key:       key,
			raw:       append([]byte(nil), value...),
			rec:       rec,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan turn admissions %s: %w", prefix, err)
	}
	return out, nil
}

// ReadTurnAdmission reads one admission record and whether it exists.
func (l *kvConsumptionLedger) ReadTurnAdmission(ctx context.Context, tenantID, accountID, sessionID string) (storedTurnAdmission, bool, error) {
	if l.kv == nil {
		return storedTurnAdmission{}, false, &ConsumptionInvalidError{Field: "store", Message: "kv store must not be nil"}
	}
	key, err := l.turnAdmissionKey(tenantID, accountID, sessionID)
	if err != nil {
		return storedTurnAdmission{}, false, err
	}
	raw, err := l.kv.Get(ctx, key)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return storedTurnAdmission{}, false, nil
		}
		return storedTurnAdmission{}, false, fmt.Errorf("read turn admission %s: %w", key, err)
	}
	if raw == nil {
		// A store that answers a missing key with no value and no error.
		return storedTurnAdmission{}, false, nil
	}
	rec, err := decodeTurnAdmission(key, raw)
	if err != nil {
		return storedTurnAdmission{}, false, err
	}
	return storedTurnAdmission{accountID: accountID, key: key, raw: raw, rec: rec}, true, nil
}

// ClearTurnAdmission deletes held if the store still holds exactly it. A
// record that carries its turn's consumption entry has the entry recorded
// first, so clearing never drops consumption the record kept: an entry the
// ledger refuses, a conflict included, fails the clear. A record that
// changed since it was read is errTurnAdmissionLost.
func (l *kvConsumptionLedger) ClearTurnAdmission(ctx context.Context, tenantID string, held storedTurnAdmission) error {
	if err := l.turnAdmissionGuard(false, true); err != nil {
		return err
	}
	if entry := held.rec.Entry; entry != nil {
		if err := admissionEntryMatches(tenantID, held.accountID, held.rec.SessionID, held.rec.TurnID, *entry); err != nil {
			return fmt.Errorf("record kept entry of turn admission %s: %w", held.key, err)
		}
		// Record is nil for an identical retry. A conflict is a ledger key
		// holding other bytes: the kept entry is unresolved, and the record
		// that keeps it stays for reconciliation.
		if err := l.Record(ctx, *entry); err != nil {
			return fmt.Errorf("record kept entry of turn admission %s: %w", held.key, err)
		}
	}
	removed, err := l.deleter.CompareAndDelete(ctx, held.key, held.raw)
	if err != nil {
		return fmt.Errorf("clear turn admission %s: %w", held.key, err)
	}
	if !removed {
		return fmt.Errorf("clear turn admission %s: %w", held.key, errTurnAdmissionLost)
	}
	return nil
}

// ClaimTurnAdmission marks held as being cleared by operator, by
// compare-and-swap. From then on its holder can neither renew nor keep it:
// each of those swaps the bytes it holds, which are gone. A record that
// changed since it was read is errTurnAdmissionLost.
func (l *kvConsumptionLedger) ClaimTurnAdmission(ctx context.Context, tenantID string, held storedTurnAdmission, operator string) (storedTurnAdmission, error) {
	next, err := l.swapTurnAdmission(ctx, tenantID, held.accountID, held.rec.SessionID, held.raw, func(rec *turnAdmission) {
		rec.ClearingBy = operator
	})
	if err != nil {
		return storedTurnAdmission{}, err
	}
	rec, err := decodeTurnAdmission(held.key, next)
	if err != nil {
		return storedTurnAdmission{}, err
	}
	return storedTurnAdmission{accountID: held.accountID, key: held.key, raw: next, rec: rec}, nil
}

// RestoreTurnAdmission puts held back in place of claimed, the record a
// refused clear claimed. A record that changed since the claim is
// errTurnAdmissionLost.
func (l *kvConsumptionLedger) RestoreTurnAdmission(ctx context.Context, tenantID string, claimed, held storedTurnAdmission) error {
	if err := l.turnAdmissionGuard(true, false); err != nil {
		return err
	}
	if claimed.key != held.key {
		return &ConsumptionInvalidError{Field: "key", Message: "a claim is restored only to the record it claimed"}
	}
	swapped, err := l.swapper.CompareAndSwap(ctx, claimed.key, claimed.raw, held.raw)
	if err != nil {
		return fmt.Errorf("restore turn admission %s of tenant %s: %w", claimed.key, tenantID, err)
	}
	if !swapped {
		return fmt.Errorf("restore turn admission %s of tenant %s: %w", claimed.key, tenantID, errTurnAdmissionLost)
	}
	return nil
}

// nodePresenceTTL is how long one beat keeps this node present: the job
// lease TTL, which the sweep that beats runs three times within.
func (s *agentServiceImpl) nodePresenceTTL() time.Duration {
	if s.leaseTTL > 0 {
		return s.leaseTTL
	}
	return DefaultJobLeaseTTL
}

// orphanNow is the time the orphaned-admission command decides by.
func (s *agentServiceImpl) orphanNow() time.Time {
	if s.orphanClock != nil {
		return s.orphanClock().UTC()
	}
	return time.Now().UTC()
}

// beatNodePresence renews this node's presence record. A service with no
// node name or no admission store has nothing to renew.
func (s *agentServiceImpl) beatNodePresence(ctx context.Context, now time.Time) error {
	store, ok := s.ledger.(turnAdmissionOrphanStore)
	if !ok || s.node == "" {
		return nil
	}
	return store.BeatNodePresence(ctx, s.node, s.incarnation, s.incarnationStarted, now, s.nodePresenceTTL())
}

// orphanStore returns the ledger's admission store and the operator asking,
// for a list and a clear alike. It refuses a request no authenticated
// operator made, and one for a tenant that is not the operator's own; that
// refusal reads as not found, as a session of another tenant does.
func (s *agentServiceImpl) orphanStore(ctx context.Context, tenantID, accountID, sessionID string) (turnAdmissionOrphanStore, string, error) {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated || subject.ID == "" {
		return nil, "", ErrTurnAdmissionOperatorRequired
	}
	if err := s.validateTenant(ctx); err != nil {
		return nil, "", err
	}
	if err := requireSegment("tenant_id", tenantID); err != nil {
		return nil, "", err
	}
	// An operator acts in its own tenant only, the system tenant's
	// included: naming a tenant is not an authorization (tenantctx.Target).
	// A request bound to no tenant has none to act in.
	caller := TenantFromContext(ctx)
	if caller != tenantID || (subject.TenantID != "" && subject.TenantID != tenantID) {
		return nil, "", &TurnAdmissionNotFoundError{TenantID: tenantID, AccountID: accountID, SessionID: sessionID}
	}
	store, ok := s.ledger.(turnAdmissionOrphanStore)
	if !ok {
		return nil, "", ErrTurnAdmissionsUnsupported
	}
	return store, subject.ID, nil
}

// holderLive decides whether held's holding node is live: its record has not
// expired, or the node incarnation that holds it is still present. A record
// whose holder names no incarnation is live while its node is present and
// was admitted after the present incarnation started. A presence that cannot be read is an error, never "gone".
func holderLive(ctx context.Context, store turnAdmissionOrphanStore, held turnAdmission, now time.Time) (bool, string, error) {
	node, incarnation := nodeOfHolder(held.Holder)
	if !now.After(held.ExpiresAt) {
		return true, "its holder renews it until " + held.ExpiresAt.Format(time.RFC3339), nil
	}
	if node == "" {
		return false, "", nil
	}
	presence, found, err := store.ReadNodePresence(ctx, node)
	if err != nil {
		var invalid *KeySegmentError
		if errors.As(err, &invalid) {
			// A holder naming no storable node has no presence to keep.
			return false, "", nil
		}
		return false, "", err
	}
	if !found || !now.Before(presence.ExpiresAt) {
		return false, "", nil
	}
	if incarnation == "" {
		// Only a process older than incarnations writes a holder naming
		// none. One admitted before the present incarnation started is its
		// predecessor's; one admitted later is kept as live.
		if held.AdmittedAt.Before(presence.StartedAt) {
			return false, "", nil
		}
		return true, "its node is present until " + presence.ExpiresAt.Format(time.RFC3339), nil
	}
	if presence.Incarnation == incarnation {
		return true, "its node is present until " + presence.ExpiresAt.Format(time.RFC3339), nil
	}
	return false, "", nil
}

func orphanOf(tenantID string, held storedTurnAdmission) OrphanedTurnAdmission {
	node, _ := nodeOfHolder(held.rec.Holder)
	return OrphanedTurnAdmission{
		TenantID:   tenantID,
		AccountID:  held.accountID,
		SessionID:  held.rec.SessionID,
		Holder:     held.rec.Holder,
		Node:       node,
		TurnID:     held.rec.TurnID,
		AdmittedAt: held.rec.AdmittedAt,
		ExpiresAt:  held.rec.ExpiresAt,
		Unrecorded: held.rec.Unrecorded,
		HoldsEntry: held.rec.Entry != nil,
	}
}

// ListOrphanedTurnAdmissions implements TurnAdmissionOrphanService.
func (s *agentServiceImpl) ListOrphanedTurnAdmissions(ctx context.Context, tenantID, accountID string) ([]OrphanedTurnAdmission, error) {
	store, _, err := s.orphanStore(ctx, tenantID, accountID, "")
	if err != nil {
		return nil, err
	}
	records, err := store.ListTurnAdmissions(ctx, tenantID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list turn admissions of tenant %s: %w", tenantID, err)
	}
	now := s.orphanNow()
	out := []OrphanedTurnAdmission{}
	for _, held := range records {
		live, _, err := holderLive(ctx, store, held.rec, now)
		if err != nil {
			return nil, fmt.Errorf("decide holder of turn admission %s: %w", held.key, err)
		}
		if !live {
			out = append(out, orphanOf(tenantID, held))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		return out[i].SessionID < out[j].SessionID
	})
	return out, nil
}

// ClearOrphanedTurnAdmission implements TurnAdmissionOrphanService.
func (s *agentServiceImpl) ClearOrphanedTurnAdmission(ctx context.Context, tenantID, accountID, sessionID string) (*OrphanedTurnAdmission, error) {
	store, operator, err := s.orphanStore(ctx, tenantID, accountID, sessionID)
	if err != nil {
		return nil, err
	}
	// The clear's audit record is part of it: without a sink that records
	// before it returns, nothing is deleted.
	durable, ok := s.storeAuditor().(DurableStoreAuditor)
	if !ok || durable == nil {
		return nil, ErrTurnAdmissionAuditUnavailable
	}
	held, found, err := store.ReadTurnAdmission(ctx, tenantID, accountID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("read turn admission of session %s: %w", sessionID, err)
	}
	if !found {
		return nil, &TurnAdmissionNotFoundError{TenantID: tenantID, AccountID: accountID, SessionID: sessionID}
	}
	orphan := orphanOf(tenantID, held)
	event := StoreAuditEvent{
		TenantID:   tenantID,
		Resource:   AuditResourceTurnAdmission,
		ResourceID: turnAdmissionAuditSubject(orphan),
		Action:     AuditActionClearOrphan,
		Actor:      operator,
	}
	refuse := func(err error) (*OrphanedTurnAdmission, error) {
		event.Success = false
		emitStoreAudit(ctx, s.storeAuditor(), event)
		return nil, err
	}
	gone := func() error {
		live, reason, err := holderLive(ctx, store, held.rec, s.orphanNow())
		if err != nil {
			return fmt.Errorf("decide holder of turn admission of session %s: %w", sessionID, err)
		}
		if live {
			return &TurnAdmissionHolderLiveError{
				TenantID: tenantID, AccountID: accountID, SessionID: sessionID, Node: orphan.Node, Reason: reason,
			}
		}
		return nil
	}
	if err := gone(); err != nil {
		return refuse(err)
	}
	// Claim the record, which fences its holder out, then decide again: a
	// heartbeat that resumed between the first decision and the claim is
	// seen here, and the claimed record is put back.
	claimed, err := store.ClaimTurnAdmission(ctx, tenantID, held, operator)
	if err != nil {
		return refuse(fmt.Errorf("claim turn admission of session %s: %w", sessionID, err))
	}
	restore := func(cause error) (*OrphanedTurnAdmission, error) {
		if err := store.RestoreTurnAdmission(ctx, tenantID, claimed, held); err != nil {
			cause = errors.Join(cause, err)
		}
		return refuse(cause)
	}
	if err := gone(); err != nil {
		return restore(err)
	}
	// The event is recorded before the delete, so no clear goes unrecorded,
	// even when the process dies before it returns; a delete that then fails
	// is recorded as a failure after it.
	event.Success = true
	if err := durable.RecordStoreEventDurably(ctx, event); err != nil {
		return restore(fmt.Errorf("%w: %w", ErrTurnAdmissionAuditUnavailable, err))
	}
	if err := store.ClearTurnAdmission(ctx, tenantID, claimed); err != nil {
		return restore(err)
	}
	return &orphan, nil
}

// turnAdmissionAuditSubject names the cleared admission: its account,
// session and the holder it was cleared from.
func turnAdmissionAuditSubject(o OrphanedTurnAdmission) string {
	return o.AccountID + keySeparator + o.SessionID + " held by " + o.Holder
}
