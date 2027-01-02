// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"sync"
	"time"

	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// StateStore persists per-conversation state so the bot can resume
// delivery watermarks across restarts.
type StateStore interface {
	LoadConversation(conversationID string) (*ConversationState, error)
	SaveConversation(state *ConversationState) error
	ListConversations() ([]*ConversationState, error)
	LoadAccount() (*SignalAccount, error)
	SaveAccount(account *SignalAccount) error
	Close() error
}

const (
	// stateDirName is the directory under the bot's state path that holds the
	// record files.
	stateDirName = "state"

	// conversationEntityType and accountEntityType are the DAO entity types of
	// the records. The DAO owns the key layout under them.
	conversationEntityType = "signalbridge_conversation"
	accountEntityType      = "signalbridge_account"

	// accountName names the one account record a bot has.
	accountName = "account"
)

// conversationRecord is the tagged entity a conversation is stored as.
type conversationRecord struct {
	ID uint64 `json:"id"`
	ConversationState
}

// EntityID implements the DAO entity contract.
func (r *conversationRecord) EntityID() uint64 { return r.ID }

// SetEntityID implements the DAO entity contract.
func (r *conversationRecord) SetEntityID(id uint64) { r.ID = id }

// RecordName implements kvstore.NamedEntity.
func (r *conversationRecord) RecordName() string { return r.ConversationID }

// accountRecord is the tagged entity the bot's Signal account is stored as.
type accountRecord struct {
	ID uint64 `json:"id"`
	SignalAccount
}

// EntityID implements the DAO entity contract.
func (r *accountRecord) EntityID() uint64 { return r.ID }

// SetEntityID implements the DAO entity contract.
func (r *accountRecord) SetEntityID(id uint64) { r.ID = id }

// RecordName implements kvstore.NamedEntity.
func (r *accountRecord) RecordName() string { return accountName }

// FileStateStore is a StateStore over go-qrdb's file storage engine: one file
// per record, readable by the owner only. Each save is on disk when it
// returns.
type FileStateStore struct {
	engine        qrdbstorage.Storage
	conversations *kvstore.NamedDAO[*conversationRecord]
	accounts      *kvstore.NamedDAO[*accountRecord]
}

// NewFileStateStore opens (or creates) the records kept under the bot's state
// path.
func NewFileStateStore(statePath string) (*FileStateStore, error) {
	const op = "signalbridge.NewFileStateStore"
	if statePath == "" {
		return nil, newError(op, ErrKindInvalidInput, "state path is required")
	}
	engine, err := qrdbstorage.NewFileStorage(filepath.Join(statePath, stateDirName))
	if err != nil {
		return nil, wrapError(op, ErrKindStorage, err, "open state directory")
	}
	kv := kvstore.NewEntityStore(engine)
	conversations, err := kvstore.NewNamedDAO(kv, conversationEntityType, func() *conversationRecord { return &conversationRecord{} })
	if err != nil {
		return nil, wrapError(op, ErrKindStorage, errors.Join(err, engine.Close()), "open conversations")
	}
	accounts, err := kvstore.NewNamedDAO(kv, accountEntityType, func() *accountRecord { return &accountRecord{} })
	if err != nil {
		return nil, wrapError(op, ErrKindStorage, errors.Join(err, engine.Close()), "open account")
	}
	return &FileStateStore{engine: engine, conversations: conversations, accounts: accounts}, nil
}

// LoadConversation returns the persisted record, or an Error with
// Kind==ErrKindNotFound if absent.
func (s *FileStateStore) LoadConversation(conversationID string) (*ConversationState, error) {
	const op = "signalbridge.FileStateStore.LoadConversation"
	rec, found, err := s.conversations.Get(context.Background(), conversationID)
	if err != nil {
		return nil, wrapError(op, ErrKindStorage, err, "read conversation")
	}
	if !found {
		return nil, newError(op, ErrKindNotFound, conversationID)
	}
	return &rec.ConversationState, nil
}

// SaveConversation upserts the record.
func (s *FileStateStore) SaveConversation(state *ConversationState) error {
	const op = "signalbridge.FileStateStore.SaveConversation"
	if state == nil || state.ConversationID == "" {
		return newError(op, ErrKindInvalidInput, "state is required and must have ConversationID")
	}
	state.UpdatedAt = time.Now().UTC()
	if err := s.conversations.Put(context.Background(), &conversationRecord{ConversationState: *state}); err != nil {
		return wrapError(op, ErrKindStorage, err, "write conversation")
	}
	return nil
}

// ListConversations returns all persisted records. A record it cannot read is
// an error, never a shorter list.
func (s *FileStateStore) ListConversations() ([]*ConversationState, error) {
	const op = "signalbridge.FileStateStore.ListConversations"
	records, err := s.conversations.List(context.Background())
	if err != nil {
		return nil, wrapError(op, ErrKindStorage, err, "list conversations")
	}
	out := make([]*ConversationState, len(records))
	for i, rec := range records {
		out[i] = &rec.ConversationState
	}
	return out, nil
}

// LoadAccount returns the persisted account or ErrKindNotFound.
func (s *FileStateStore) LoadAccount() (*SignalAccount, error) {
	const op = "signalbridge.FileStateStore.LoadAccount"
	rec, found, err := s.accounts.Get(context.Background(), accountName)
	if err != nil {
		return nil, wrapError(op, ErrKindStorage, err, "read account")
	}
	if !found {
		return nil, newError(op, ErrKindNotFound, "no account on file")
	}
	return &rec.SignalAccount, nil
}

// SaveAccount upserts the account record.
func (s *FileStateStore) SaveAccount(account *SignalAccount) error {
	const op = "signalbridge.FileStateStore.SaveAccount"
	if account == nil {
		return newError(op, ErrKindInvalidInput, "account is required")
	}
	if err := s.accounts.Put(context.Background(), &accountRecord{SignalAccount: *account}); err != nil {
		return wrapError(op, ErrKindStorage, err, "write account")
	}
	return nil
}

// Close releases the record files.
func (s *FileStateStore) Close() error {
	if err := s.engine.Close(); err != nil {
		return wrapError("signalbridge.FileStateStore.Close", ErrKindStorage, err, "close state directory")
	}
	return nil
}

// =============================================================================
// MemoryStateStore — simpler, used in tests.
// =============================================================================

// MemoryStateStore is a pure in-memory StateStore with no file
// persistence. Created via NewMemoryStateStore. Safe for concurrent
// use.
type MemoryStateStore struct {
	mu            sync.Mutex
	conversations map[string]*ConversationState
	account       *SignalAccount
}

// NewMemoryStateStore constructs an empty in-memory store.
func NewMemoryStateStore() *MemoryStateStore {
	return &MemoryStateStore{conversations: make(map[string]*ConversationState)}
}

// LoadConversation implements StateStore.
func (s *MemoryStateStore) LoadConversation(conversationID string) (*ConversationState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.conversations[conversationID]
	if !ok {
		return nil, &Error{Op: "signalbridge.MemoryStateStore.LoadConversation", Kind: ErrKindNotFound, Msg: conversationID}
	}
	cp := *rec
	if rec.InvocationTimestamps != nil {
		cp.InvocationTimestamps = make(map[string]int64, len(rec.InvocationTimestamps))
		for k, v := range rec.InvocationTimestamps {
			cp.InvocationTimestamps[k] = v
		}
	}
	cp.EarlierDeliveredSeqs = maps.Clone(rec.EarlierDeliveredSeqs)
	return &cp, nil
}

// SaveConversation implements StateStore.
func (s *MemoryStateStore) SaveConversation(state *ConversationState) error {
	if state == nil || state.ConversationID == "" {
		return newError("signalbridge.MemoryStateStore.SaveConversation", ErrKindInvalidInput, "state required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state.UpdatedAt = time.Now().UTC()
	s.conversations[state.ConversationID] = state
	return nil
}

// ListConversations implements StateStore.
func (s *MemoryStateStore) ListConversations() ([]*ConversationState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*ConversationState, 0, len(s.conversations))
	for _, r := range s.conversations {
		cp := *r
		out = append(out, &cp)
	}
	return out, nil
}

// LoadAccount implements StateStore.
func (s *MemoryStateStore) LoadAccount() (*SignalAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.account == nil {
		return nil, &Error{Op: "signalbridge.MemoryStateStore.LoadAccount", Kind: ErrKindNotFound}
	}
	cp := *s.account
	return &cp, nil
}

// SaveAccount implements StateStore.
func (s *MemoryStateStore) SaveAccount(account *SignalAccount) error {
	if account == nil {
		return newError("signalbridge.MemoryStateStore.SaveAccount", ErrKindInvalidInput, "account required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *account
	s.account = &cp
	return nil
}

// Close implements StateStore.
func (s *MemoryStateStore) Close() error { return nil }

// Compile-time interface compliance.
var (
	_ StateStore = (*FileStateStore)(nil)
	_ StateStore = (*MemoryStateStore)(nil)
)
