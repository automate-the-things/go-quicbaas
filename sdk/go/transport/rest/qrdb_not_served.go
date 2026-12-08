package rest

import (
	"context"

	"github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// BarrierChangePassphrase is not served over REST.
func (b *BarrierClient) BarrierChangePassphrase(context.Context, *qrdbtransport.BarrierChangePassphraseRequest) error {
	return &qrdbtransport.NotImplementedError{Method: "BarrierChangePassphrase"}
}

// BarrierClusterUnseal is not served over REST.
func (b *BarrierClient) BarrierClusterUnseal(context.Context) (*qrdbtransport.ClusterSeal, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "BarrierClusterUnseal"}
}

// BarrierRekeyStart is not served over REST.
func (b *BarrierClient) BarrierRekeyStart(context.Context, *qrdbtransport.RekeyStartRequest) (*qrdbtransport.QuorumRound, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "BarrierRekeyStart"}
}

// BarrierOfficerRevoke is not served over REST.
func (b *BarrierClient) BarrierOfficerRevoke(context.Context, *qrdbtransport.OfficerRevokeRequest) (*qrdbtransport.QuorumRound, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "BarrierOfficerRevoke"}
}

// VerifyChain is not served over REST.
func (c *QRDBAuditClient) VerifyChain(context.Context) (*qrdbtransport.AuditVerifyResult, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "VerifyChain"}
}

// VerifyReplicatedChain is not served over REST.
func (c *QRDBAuditClient) VerifyReplicatedChain(context.Context, string) (*qrdbtransport.ChainContinuityResult, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "VerifyReplicatedChain"}
}

// CredentialSetRotationPolicy is not served over REST.
func (c *CredentialClient) CredentialSetRotationPolicy(context.Context, *qrdbtransport.CredentialSetRotationPolicyRequest) error {
	return &qrdbtransport.NotImplementedError{Method: "CredentialSetRotationPolicy"}
}

// CredentialRotationPolicy is not served over REST.
func (c *CredentialClient) CredentialRotationPolicy(context.Context, string) (*qrdbtransport.CredentialRotationPolicyResponse, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "CredentialRotationPolicy"}
}

// CredentialMigrationConflicts is not served over REST.
func (c *CredentialClient) CredentialMigrationConflicts(context.Context) (*qrdbtransport.CredentialMigrationConflictsResponse, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "CredentialMigrationConflicts"}
}

// CredentialResolveMigrationConflict is not served over REST.
func (c *CredentialClient) CredentialResolveMigrationConflict(context.Context, *qrdbtransport.CredentialResolveMigrationConflictRequest) error {
	return &qrdbtransport.NotImplementedError{Method: "CredentialResolveMigrationConflict"}
}

// CredentialRetrieveBuffer returns the credential value CredentialRetrieve
// answers in protected memory; the caller must Destroy the buffer.
func (c *CredentialClient) CredentialRetrieveBuffer(ctx context.Context, name string) (*secure.Buffer, error) {
	value, err := c.CredentialRetrieve(ctx, name)
	if err != nil {
		return nil, err
	}
	defer secure.Wipe(value)
	return secure.NewBufferFromBytes(value)
}

// CredentialRetrieveVersionBuffer returns the value CredentialRetrieveVersion
// answers in protected memory; the caller must Destroy the buffer.
func (c *CredentialClient) CredentialRetrieveVersionBuffer(ctx context.Context, req *qrdbtransport.CredentialRetrieveVersionRequest) (*secure.Buffer, error) {
	resp, err := c.CredentialRetrieveVersion(ctx, req)
	if err != nil {
		return nil, err
	}
	defer secure.Wipe(resp.Value)
	return secure.NewBufferFromBytes(resp.Value)
}
