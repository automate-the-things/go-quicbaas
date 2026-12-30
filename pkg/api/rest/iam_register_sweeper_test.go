//go:build rest

package rest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestRegistrationSweeperSurvivesRouterRebuildStopsOnShutdown: the server
// builds one registration sweeper, a router rebuild keeps it rather than
// starting another, and Shutdown stops it.
func TestRegistrationSweeperSurvivesRouterRebuildStopsOnShutdown(t *testing.T) {
	handler := setupSelfRegHandler(t, config.IAMSelfServiceRegistrationConfig{})
	server := handler.server

	sweeper := server.registrationSweeper
	require.NotNil(t, sweeper, "NewServer builds the sweeper")

	server.setupRouter()
	server.SetSealedWindowHandler(nil)
	assert.Same(t, sweeper, server.registrationSweeper, "a router rebuild keeps the one sweeper")
	assert.False(t, sweeper.stopped.Load(), "a router rebuild does not stop the sweeper")

	server.startRegistrationSweeper()
	assert.Same(t, sweeper, server.registrationSweeper, "a second start builds no second sweeper")

	require.NoError(t, server.Shutdown(context.Background()))
	assert.True(t, sweeper.stopped.Load(), "Shutdown stops the sweeper")
}
