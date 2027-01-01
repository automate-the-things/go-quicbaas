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

package service

import (
	"context"
	stderrors "errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// oneFailure fails the store step it names once.
type oneFailure struct {
	mu   sync.Mutex
	step string
}

var errStepOnce = stderrors.New("store down once")

func (f *oneFailure) at(step string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.step != step {
		return nil
	}
	f.step = ""
	return errStepOnce
}

// failOneTokenStep is a token store that fails at one step of a sign-out.
type failOneTokenStep struct {
	*iam.MemoryStorage
	failure *oneFailure
	target  string
	mu      sync.Mutex
	ended   bool
}

func (s *failOneTokenStep) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*iam.Token, error) {
	s.mu.Lock()
	step := "first listing"
	if s.ended {
		step = "further listing"
	}
	s.mu.Unlock()
	if err := s.failure.at(step); err != nil {
		return nil, err
	}
	return s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
}

func (s *failOneTokenStep) RevokeToken(ctx context.Context, jti string) error {
	if jti == s.target {
		if err := s.failure.at("token to sign out"); err != nil {
			return err
		}
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func (s *failOneTokenStep) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if err := s.failure.at("refresh token"); err != nil {
		return false, err
	}
	won, err := s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
	s.mu.Lock()
	s.ended = s.ended || won
	s.mu.Unlock()
	return won, err
}

// failOneRecordDelete is a session store that fails at the record step.
type failOneRecordDelete struct {
	*iam.MemorySessionExtStorage
	failure *oneFailure
}

func (s *failOneRecordDelete) Delete(ctx context.Context, sessionID string) error {
	if err := s.failure.at("record"); err != nil {
		return err
	}
	return s.MemorySessionExtStorage.Delete(ctx, sessionID)
}

// A request that names the token to sign out apart from the one that
// authenticates it can be repeated as it is after every failed step, when both
// are access tokens of one login.
func TestAuthService_LogoutOfASecondTokenCanBeRepeated(t *testing.T) {
	for _, step := range []string{"first listing", "refresh token", "further listing", "record", "token to sign out"} {
		t.Run(step, func(t *testing.T) {
			ctx := context.Background()
			users, failure := iam.NewMemoryStorage(), &oneFailure{}
			tokens := &failOneTokenStep{MemoryStorage: users, failure: failure}
			records := &failOneRecordDelete{MemorySessionExtStorage: iam.NewMemorySessionExtStorage(), failure: failure}
			svc, provider := newSessionAuthServiceWithStores(t, users, tokens, records)
			seedSessionUser(t, users)
			target, refresh := issueSession(t, provider)
			renewed, err := svc.RefreshToken(ctx, &RefreshTokenRequest{RefreshToken: refresh})
			require.NoError(t, err)
			claims, err := provider.ValidateAccessToken(ctx, target)
			require.NoError(t, err)
			tokens.target, tokens.ended = claims.JTI, false
			require.NoError(t, records.Create(ctx, &iam.SessionExt{
				ID: claims.SessionID, UserID: claims.UserID, TenantID: claims.TenantID, TokenHash: "hash",
				Created: time.Now(), LastActive: time.Now(), ExpiresAt: time.Now().Add(time.Hour),
			}))
			caller := metadata.NewIncomingContext(sessionCallerContext(2), metadata.Pairs("authorization", "Bearer "+renewed.AccessToken))

			failure.step = step
			_, err = svc.Logout(caller, &LogoutRequest{AccessToken: target})
			var refused *errors.QBError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, errors.ErrStorage, refused.Code)
			require.Empty(t, failure.step, "the step was not reached")
			for what, token := range map[string]string{"to sign out": target, "of the request": renewed.AccessToken} {
				_, err = svc.ValidateToken(ctx, &ValidateTokenRequest{AccessToken: token})
				require.NoError(t, err, "the token %s after the failed sign-out", what)
			}

			_, err = svc.Logout(caller, &LogoutRequest{AccessToken: target})
			require.NoError(t, err, "the same call again")
			for what, token := range map[string]string{"to sign out": target, "of the request": renewed.AccessToken} {
				_, err = svc.ValidateToken(ctx, &ValidateTokenRequest{AccessToken: token})
				assert.Error(t, err, "the token %s after the sign-out", what)
			}
			_, err = svc.RefreshToken(ctx, &RefreshTokenRequest{RefreshToken: renewed.RefreshToken})
			assert.Error(t, err, "the refresh token after the sign-out")
			_, err = records.Get(ctx, claims.SessionID)
			assert.ErrorIs(t, err, iam.ErrSessionNotFound)
		})
	}
}
