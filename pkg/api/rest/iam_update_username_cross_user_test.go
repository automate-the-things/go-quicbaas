//go:build rest

package rest

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A username is the password-login handle and a caller-resolution key, so
// renaming another user is a credential change: it needs tenants:create, as
// an email or auth_methods change does, and a user may rename themselves.

func TestUpdateUser_CrossUserUsernameWithoutTenantsCreateIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)
	victim := f.createVictim(t)

	w := f.updateUserID(victim.ID, `{"username":"mallory-owned"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "victim", f.storedUser(t, victim.ID).Username)
}

func TestUpdateUser_CrossUserUsernameWithTenantsCreatePasses(t *testing.T) {
	f := newRoleAssignFixture(t, false)
	victim := f.createVictim(t)

	w := f.updateUserID(victim.ID, `{"username":"victim-renamed"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "victim-renamed", f.storedUser(t, victim.ID).Username)
}

func TestUpdateUser_SelfUsernamePassesWithoutTenantsCreate(t *testing.T) {
	f := newRoleAssignFixture(t, true)

	w := f.updateUserID(f.user.ID, `{"username":"mallory-renamed"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "mallory-renamed", f.storedUser(t, f.user.ID).Username)
	assert.Empty(t, f.authz.made(), "a self username change consulted the authorizer")
}
