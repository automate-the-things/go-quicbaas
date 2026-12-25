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

package fleet

import (
	"context"
	"os"
	"path/filepath"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// credentialsEntityType is the DAO entity type of the node's enrollment
// credentials.
const credentialsEntityType = "fleet_credentials"

// credentialsRecordID is the entity ID of the one credentials record a work
// directory holds.
const credentialsRecordID uint64 = 1

// credentialsRecord is the tagged entity the enrollment credentials are
// stored as. persistedCredentials is also the enroll response's wire shape,
// so the entity ID stays outside it.
type credentialsRecord struct {
	ID          uint64               `json:"id"`
	Credentials persistedCredentials `json:"credentials"`
}

// EntityID implements the DAO entity contract.
func (c *credentialsRecord) EntityID() uint64 { return c.ID }

// SetEntityID implements the DAO entity contract.
func (c *credentialsRecord) SetEntityID(id uint64) { c.ID = id }

func openCredentialsStore(dir string) (*kvstore.FileDAO[*credentialsRecord], error) {
	return kvstore.OpenFileDAO(dir, credentialsEntityType, func() *credentialsRecord { return &credentialsRecord{} })
}

// credentialsPath returns the directory of the credentials store inside the
// daemon's work directory.
func credentialsPath(cfg *Config) string {
	return filepath.Join(cfg.WorkDir, CredentialsDirName)
}

// readCredentials loads the credentials stored under dir. ok=false with no
// error means there are none; any other failure is
// *EnrollmentCredentialsReadError. Reading never creates the store.
func readCredentials(ctx context.Context, dir string) (*persistedCredentials, bool, error) {
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, &EnrollmentCredentialsReadError{Path: dir, Cause: err}
	}
	store, err := openCredentialsStore(dir)
	if err != nil {
		return nil, false, &EnrollmentCredentialsReadError{Path: dir, Cause: err}
	}
	defer func() { _ = store.Close() }()
	rec, err := store.Get(ctx, credentialsRecordID)
	if err != nil {
		if qrdbsdk.IsDAONotFound(err) {
			return nil, false, nil
		}
		return nil, false, &EnrollmentCredentialsReadError{Path: dir, Cause: err}
	}
	if err := validateBootstrapResponse(&rec.Credentials); err != nil {
		return nil, false, &EnrollmentCredentialsReadError{Path: dir, Cause: err}
	}
	return &rec.Credentials, true, nil
}

// writeCredentials stores creds under dir, replacing the credentials there.
// The control plane returns a client secret once, so the save finishes even
// when ctx is cancelled after the exchange.
func writeCredentials(ctx context.Context, dir string, creds *persistedCredentials) error {
	store, err := openCredentialsStore(dir)
	if err != nil {
		return &EnrollmentCredentialsSaveError{Path: dir, Cause: err}
	}
	defer func() { _ = store.Close() }()
	rec := &credentialsRecord{ID: credentialsRecordID, Credentials: *creds}
	if err := store.Save(context.WithoutCancel(ctx), rec); err != nil {
		return &EnrollmentCredentialsSaveError{Path: dir, Cause: err}
	}
	return nil
}
