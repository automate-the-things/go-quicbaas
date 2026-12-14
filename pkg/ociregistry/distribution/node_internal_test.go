package distribution

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnavailableAttestor_RefusesQuotesAndIssuesNonces(t *testing.T) {
	var a unavailableAttestor
	_, err := a.VerifyQuote(context.Background(), []byte("q"), []byte("s"), []byte("aik"), []byte("n"))
	require.ErrorAs(t, err, &AttestorUnavailableError{})
	require.NotEmpty(t, err.Error())
	nonce, err := a.GenerateNonce(context.Background())
	require.NoError(t, err)
	require.Len(t, nonce, 32)
}

func TestVerifiedWorkloadPolicy(t *testing.T) {
	d, err := VerifiedWorkloadPolicy{}.Evaluate(context.Background(), "registry.access", map[string]any{"client_id": pusherID})
	require.NoError(t, err)
	require.True(t, d.Allow)
	d, err = VerifiedWorkloadPolicy{}.Evaluate(context.Background(), "registry.access", map[string]any{})
	require.NoError(t, err)
	require.False(t, d.Allow)
}
