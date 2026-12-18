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

package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"

	clusterenroll "github.com/jeremyhahn/go-qrdb/sdk/go/clusterenroll"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"
	clustercasdk "github.com/jeremyhahn/go-xkms/sdk/go/clusterca"
	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// clusterCAShardID is the qrdb shard whose replicated KV store holds the cluster
// CA key blobs under the barrier strategy. It shares the default control-plane
// shard, like ACME state.
const clusterCAShardID uint64 = 0

// defaultRaftTrustDomain is the SPIFFE trust domain stamped into auto-provisioned
// Raft node certificates when RaftEnrollment.TrustDomain is unset. Defined here
// (untagged) so both the raft cluster wiring and the untagged CA/ACME helpers
// can reference it.
const defaultRaftTrustDomain = "quicbaas.cluster"

// clusterCACacheSubdir is the data-dir subdirectory the cluster-enrollment
// provisioner (go-xkms clusterca) writes its first-node CA cache and node-local
// keys into. It mirrors the xkms layout so the two products behave identically.
const clusterCACacheSubdir = "cluster-ca"

// defaultClusterCACNSuffix is appended to the CA root common name to derive the
// dedicated cluster intermediate CN when the operator leaves ClusterCACN unset.
const defaultClusterCACNSuffix = " Cluster CA"

// clusterACMEEnabled reports whether TPM-attested ACME cluster enrollment is
// configured. It gates every cluster-CA behavior so non-cluster and non-ACME
// deployments keep the existing single-root CA path byte-for-byte.
func (s *Server) clusterACMEEnabled() bool {
	return s.getEffectiveMode() == config.ServerModeCluster &&
		s.config.Raft.RaftEnrollment.ACME.Enabled
}

// clusterCACommonName resolves the dedicated cluster intermediate CN: the
// operator-configured ClusterCACN, or a default derived from the CA root name.
func (s *Server) clusterCACommonName() string {
	if cn := s.config.Raft.RaftEnrollment.ClusterCACN; cn != "" {
		return cn
	}
	root := s.config.CA.RootCommonName
	if root == "" {
		root = "QuicBaaS Root CA"
	}
	return root + defaultClusterCACNSuffix
}

// clusterCACacheDir is the node-local directory the cluster provisioner uses for
// the CA cache, node-local keys, and staged certificate set.
func (s *Server) clusterCACacheDir() string {
	return filepath.Join(standaloneQRDBDataDir(s.config), clusterCACacheSubdir)
}

// clusterCAKeyProtection builds the KeyProtection for the cluster CA keystore
// from the cluster enrollment configuration. The operator passphrase is moved
// into a sealed enclave here, at the composition root, because go-xkms holds
// it only as a *secure.Secret so the plaintext is never a long-lived Go string
// on its side. An empty passphrase leaves passphrase mode disabled.
func (s *Server) clusterCAKeyProtection() (clustercasdk.KeyProtection, error) {
	enr := s.config.Raft.RaftEnrollment
	protection := clustercasdk.KeyProtection{
		Mode:          clustercasdk.KeyProtectionMode(enr.CAKeyProtection),
		AllowInsecure: clustercasdk.KeyProtectionMode(enr.CAKeyProtection) == clustercasdk.KeyProtectNone,
	}
	if enr.CAKeyPassphrase != "" {
		passphrase, err := newClusterCAPassphrase([]byte(enr.CAKeyPassphrase))
		if err != nil {
			return clustercasdk.KeyProtection{}, &ClusterCAPassphraseError{Cause: err}
		}
		protection.Passphrase = passphrase
	}
	return protection, nil
}

// newClusterCAPassphrase seals the cluster CA passphrase into protected
// memory. It is a package variable so the failure path can be exercised: the
// enclave needs locked pages the kernel may refuse, and that must fail the
// cluster CA rather than run it with no passphrase.
var newClusterCAPassphrase = secure.NewSecret

// clusterStrategyDeps assembles the dependencies a cluster CA key strategy
// needs. Pre-node calls pass nil replicated storage (bootstrap); post-node calls
// (initializeCA) pass the qrdb-routed replicated stores.
func (s *Server) clusterStrategyDeps(replicatedKey, replicatedCert xkmssdk.StorageBackend) (*clustercasdk.StrategyDeps, error) {
	protection, err := s.clusterCAKeyProtection()
	if err != nil {
		return nil, err
	}
	deps := &clustercasdk.StrategyDeps{
		NodeLocalDataDir:      s.clusterCACacheDir(),
		CAConfig:              s.clusterCAConfig,
		Protection:            protection,
		ReplicatedKeyStorage:  replicatedKey,
		ReplicatedCertStorage: replicatedCert,
		// Bootstrapping is true on the node that pre-stages the CA (no joiner
		// directory URL) — the tpm-kek strategy generates the cluster seed only
		// there; joiners fetch it after enrollment.
		Bootstrapping: s.config.Raft.RaftEnrollment.ACME.DirectoryURL == "",
		Logger:        slog.Default(),
	}
	// The TPM sealer + credential activator (tpm-kek strategy) is the single
	// shared TPM opened by the seal strategy, when TPM-backed. Absent → tpm-kek
	// fails closed (it requires a TPM).
	if s.sealTPM2Backend != nil {
		deps.TPMSealer = s.sealTPM2Backend
		deps.Credentials = s.sealTPM2Backend.TPM()
	}
	return deps, nil
}

// resolveClusterCARuntimeBackend resolves this node's runtime cluster CA
// keystore via the configured strategy, over the replicated (qrdb-routed,
// barrier-encrypted) datastore. For the barrier strategy the first node's
// bootstrap key is promoted into the replicated store and every node loads it,
// so any node can issue.
func (s *Server) resolveClusterCARuntimeBackend() (xkmssdk.ServiceBackend, error) {
	kvBackend, err := s.clusterCAShardStorage()
	if err != nil {
		return nil, err
	}
	replicatedKey, err := xkmssdk.NewStoragePrefixBackend(kvBackend, "cluster-ca-keys/")
	if err != nil {
		return nil, err
	}
	replicatedCert, err := xkmssdk.NewStoragePrefixBackend(kvBackend, "cluster-ca-certs/")
	if err != nil {
		return nil, err
	}
	deps, err := s.clusterStrategyDeps(replicatedKey, replicatedCert)
	if err != nil {
		return nil, err
	}
	return s.clusterCAKeyStrategy.RuntimeBackend(context.Background(), deps)
}

// clusterCARevocationStore returns the cluster CA's revocation store over the
// same replicated (qrdb-routed, barrier-encrypted) shard as its keys and
// certificates. Any node can issue, so any node can revoke, and every node's
// CRL must reflect every revocation — which a node-local store cannot give.
func (s *Server) clusterCARevocationStore() (xkmssdk.StorageBackend, error) {
	kvBackend, err := s.clusterCAShardStorage()
	if err != nil {
		return nil, err
	}
	return xkmssdk.NewStoragePrefixBackend(kvBackend, "cluster-ca-revocations/")
}

// clusterCASerialsPrefix keys the cluster CA's used serial numbers in the
// control-plane shard.
const clusterCASerialsPrefix = "cluster-ca-serials/"

// clusterCASerialStore returns the cluster CA's serial-number store on the
// one embedded qrdb node, beside its revocations. Any node can issue, so the
// collision check behind each new serial must see every node's serials, and
// they must outlive a replaced node: a node-local file store gives neither.
func (s *Server) clusterCASerialStore() (xkmssdk.StorageBackend, error) {
	kvBackend, err := s.clusterCAShardStorage()
	if err != nil {
		return nil, err
	}
	return xkmssdk.NewStoragePrefixBackend(kvBackend, clusterCASerialsPrefix)
}

// errClusterCANoQRDBNode refuses the cluster CA stores when the qrdb node they
// live on is not running.
var errClusterCANoQRDBNode = errors.New("the cluster CA stores need the qrdb node, which is not running")

// clusterCAShardStorage returns the replicated KV store of the cluster CA's
// shard. initializeCA runs once the qrdb node is online but before
// startService builds s.qrdbClient, so the store is reached through the
// running node's own client when there is no sharded client yet.
func (s *Server) clusterCAShardStorage() (xkmssdk.StorageBackend, error) {
	sharded := s.qrdbClient
	if sharded == nil {
		node := s.getQRDBNode()
		if node == nil {
			return nil, errClusterCANoQRDBNode
		}
		sharded = newNodeBackedShardedClient(node)
	}
	shardClient, err := sharded.ForShard(clusterCAShardID)
	if err != nil {
		return nil, fmt.Errorf("reach the cluster CA shard %d: %w", clusterCAShardID, err)
	}
	return xkmssdk.NewQRDBStorageBackend(shardClient.KV()), nil
}

// ClusterSecretDeliveryService builds the post-enrollment secret-delivery
// service for the active cluster CA key strategy, or nil when the strategy
// delivers no enrollment material (barrier/hsm) or no cluster strategy is
// active. Joining nodes fetch their wrapped provisioning material (the tpm-kek
// seed) from its Handler after enrollment; the requester is authorized by its
// cluster-CA-signed certificate.
func (s *Server) ClusterSecretDeliveryService() *clustercasdk.SecretDeliveryService {
	if s.clusterCAKeyStrategy == nil {
		return nil
	}
	es, ok := clustercasdk.EnrollmentSecretStrategyOf(s.clusterCAKeyStrategy)
	if !ok {
		return nil
	}
	var pool *x509.CertPool
	if s.xkmsCA != nil {
		if p, err := s.xkmsCA.CABundleCertPool(); err == nil {
			pool = p
		}
	}
	svc := clustercasdk.NewSecretDeliveryService(slog.Default(), pool, es.SecretProvider())
	if !svc.HasProviders() {
		return nil
	}
	return svc
}

// clusterACMEIssuerCN returns the dedicated cluster intermediate CN that
// enroll-01 (TCG-CSR-IDEVID) issuance should chain to, or "" to keep default
// issuance. It is active only when cluster ACME enrollment is enabled.
func (s *Server) clusterACMEIssuerCN() string {
	if !s.clusterACMEEnabled() {
		return ""
	}
	return s.clusterCACommonName()
}

// buildClusterPreSignHooks returns the pre-sign hook registry for the ACME
// server. When cluster ACME enrollment is enabled it registers the SPIFFE
// node-identity URI-SAN hook so enrolling nodes' transport certificates carry
// spiffe://<trust-domain>/node/<raft-address>, derived from the TCG permanent
// identifier the joiner presents (clusterenroll.NodeURI is the single source of
// truth for the format). Returns nil when cluster ACME enrollment is off,
// leaving ordinary ACME issuance untouched.
func (s *Server) buildClusterPreSignHooks() *xkmsacme.ACMEOrderPreSignHookRegistry {
	if !s.clusterACMEEnabled() {
		return nil
	}
	trustDomain := s.config.Raft.RaftEnrollment.TrustDomain
	if trustDomain == "" {
		trustDomain = defaultRaftTrustDomain
	}
	registry := xkmsacme.NewACMEOrderPreSignHookRegistry()
	registry.Register(xkmsacme.NewACMEPermanentIdentifierURISANHook(func(permanentID string) string {
		return clusterenroll.NodeURI(trustDomain, permanentID)
	}))
	return registry
}

// buildClusterCAMultiIdentityConfig builds the CA hierarchy the cluster ACME
// first node pre-stages and the runtime CA loads: the existing root plus a
// dedicated cluster intermediate (root signs it) that issues Raft transport
// certificates. It deliberately does NOT set a signing-key password here — in
// cluster-ACME mode the node-local CA keystore is protected by KeyProtection
// (clustercasdk.NewNodeLocalBackends injects the resolved keystore password into
// these identities), so the two paths agree on the key encryption.
//
// The keystore type comes from caStoreType so an operator directing the CA
// signing key at a hardware backend is honored for both identities.
func (s *Server) buildClusterCAMultiIdentityConfig(caStoreType xkmssdk.StoreType) *xkmssdk.TrustedCAMultiIdentityConfig {
	keyAlgo := xkmssdk.AlgorithmECDSA
	if s.config.CA.RootKeyAlgorithm == "RSA" {
		keyAlgo = xkmssdk.AlgorithmRSA
	}
	newKeyConfig := func() *xkmssdk.KeyConfig {
		kc := &xkmssdk.KeyConfig{
			KeyAlgorithm:       keyAlgo,
			KeyType:            xkmssdk.KeyTypeStringCA,
			Hash:               xkmssdk.HashSHA256,
			SignatureAlgorithm: xkmssdk.SigECDSAWithSHA256,
			StoreType:          caStoreType,
			ECCConfig:          &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP256},
		}
		if keyAlgo == xkmssdk.AlgorithmRSA {
			kc.RSAConfig = &xkmssdk.KeyRSAConfig{KeySize: 2048}
			kc.SignatureAlgorithm = xkmssdk.SigSHA256WithRSA
			kc.ECCConfig = nil
			return kc
		}
		switch s.config.CA.RootKeyCurve {
		case "P-384":
			kc.ECCConfig = &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP384}
			kc.SignatureAlgorithm = xkmssdk.SigECDSAWithSHA384
		case "P-521":
			kc.ECCConfig = &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP521}
			kc.SignatureAlgorithm = xkmssdk.SigECDSAWithSHA512
		}
		return kc
	}

	rootCN := s.config.CA.RootCommonName
	if rootCN == "" {
		rootCN = "QuicBaaS Root CA"
	}
	rootValid := s.config.CA.RootValidYears
	if rootValid == 0 {
		rootValid = 10
	}
	intermediateValid := s.config.CA.IntermediateValidYears
	if intermediateValid == 0 {
		intermediateValid = 5
	}

	return &xkmssdk.TrustedCAMultiIdentityConfig{
		Identity: []xkmssdk.TrustedCAIdentity{
			{
				Subject: xkmssdk.TrustedCASubject{
					CommonName:   rootCN,
					Organization: s.config.CA.RootOrganization,
				},
				Valid:  rootValid,
				Keys:   []*xkmssdk.KeyConfig{newKeyConfig()},
				IsRoot: true,
			},
			{
				// Dedicated cluster intermediate — root signs it (ParentCA), and
				// it issues Raft node transport certificates. Root signs
				// intermediates only, keeping the FedRAMP/PCI posture.
				Subject: xkmssdk.TrustedCASubject{
					CommonName:   s.clusterCACommonName(),
					Organization: s.config.CA.RootOrganization,
				},
				Valid:    intermediateValid,
				Keys:     []*xkmssdk.KeyConfig{newKeyConfig()},
				ParentCA: rootCN,
				IsRoot:   false,
			},
		},
		// The root remains the issuing identity for ordinary (TLS server) certs;
		// only cluster node certs route through the intermediate via ClusterCACN.
		SelectedCA:          0,
		DefaultValidityDays: s.config.CA.DefaultValidityDays,
		HomeDir:             standaloneQRDBDataDir(s.config),
	}
}

// adoptStagedClusterCACerts imports the full CA certificate set the cluster ACME
// first-node pre-stage persisted (clustercasdk.StagedCACertsPath) into the
// runtime CA's certificate store, so the CA's Load — which verifies every
// configured intermediate — succeeds without re-running Init (which would fork a
// second root). It is a no-op when no staged material is present (non-cluster
// deployments, joining nodes, or a subsequent boot after adoption), so it is
// safe to call unconditionally before Load. The staged set is checked whole
// (adoptClusterCAHierarchy) before its first certificate is stored, and a
// storage failure is returned, never taken for a duplicate.
func (s *Server) adoptStagedClusterCACerts(cs xkmssdk.CertStore, identities []xkmssdk.TrustedCAIdentity, anchors []*x509.Certificate, verifySigners func(map[string]*x509.Certificate) error) error {
	path := clustercasdk.StagedCACertsPath(s.clusterCACacheDir())
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	var staged []*x509.Certificate
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, parseErr := x509.ParseCertificate(block.Bytes)
		if parseErr != nil {
			return parseErr
		}
		staged = append(staged, cert)
	}
	if len(staged) == 0 {
		return nil
	}
	// The whole staged set is checked before anything is stored: it must
	// hold every configured certificate, agree with the certificates the
	// store already holds, chain, hold a trust anchor this node enrolled
	// against and certify the runtime signing keys. A staged set that fails
	// any check leaves the store as it was.
	// The staged set and the hierarchy the enrollment delivered are checked
	// against each other before the first write: a staged certificate that
	// differs from the enrolled one for its identity is a conflict, and
	// nothing staged is stored.
	if _, err := clusterCACandidatesByCN(identities, append(append([]*x509.Certificate(nil), staged...), s.clusterEnrollment.caCertificates()...)); err != nil {
		return err
	}
	adopted, err := adoptClusterCAHierarchy(identities, staged, cs, anchors, verifySigners, true)
	if err != nil {
		return err
	}
	if adopted {
		s.logger.Info("Adopted the staged cluster CA hierarchy into the node's certificate store")
	}
	return nil
}

// clusterEnrollmentMaterial is what cluster ACME enrollment gave this node
// before the qrdb node started: its transport certificate and key, and the
// cluster trust anchors it enrolled against.
type clusterEnrollmentMaterial struct {
	certificate tls.Certificate
	anchors     []*x509.Certificate
	// chain holds the CA certificates of the enrollment certificate's
	// chain (the cluster intermediate that issued it).
	chain []*x509.Certificate
}

// errClusterEnrollmentNoAnchor refuses enrollment material without a trust
// anchor: nothing could authenticate the cluster CA hierarchy against it.
var errClusterEnrollmentNoAnchor = errors.New("the cluster enrollment material holds no trust anchor")

// newClusterEnrollmentMaterial builds the enrollment material from the
// PEM-encoded trust anchors and either a pre-built certificate (a
// hardware-resident key) or a PEM certificate and key.
func newClusterEnrollmentMaterial(caPEM, certPEM, keyPEM []byte, prebuilt *tls.Certificate) (*clusterEnrollmentMaterial, error) {
	var anchors []*x509.Certificate
	for rest := caPEM; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse a cluster trust anchor: %w", err)
		}
		anchors = append(anchors, cert)
	}
	if len(anchors) == 0 {
		return nil, errClusterEnrollmentNoAnchor
	}
	material := &clusterEnrollmentMaterial{anchors: anchors}
	if prebuilt != nil {
		material.certificate = *prebuilt
	} else {
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return nil, fmt.Errorf("load the cluster enrollment certificate: %w", err)
		}
		material.certificate = pair
	}
	for i, der := range material.certificate.Certificate {
		if i == 0 {
			continue // the node's own certificate
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("parse the cluster enrollment certificate chain: %w", err)
		}
		if cert.IsCA {
			material.chain = append(material.chain, cert)
		}
	}
	return material, nil
}

// sealedListenerTLS returns the TLS configuration the sealed-window
// listeners serve with. The operator's API certificate and key, when
// configured, are served as after the unseal; without them the listeners
// serve this node's enrollment certificate. The configured client CA and the
// cluster trust anchors are the client CAs, and the configured client
// authentication applies: mutual TLS that security.tls_client_auth or
// security.require_mtls makes mandatory is mandatory in the sealed window too.
func (s *Server) sealedListenerTLS() (*tls.Config, error) {
	sec := s.config.Security
	tlsConfig := &tls.Config{
		ClientCAs:  x509.NewCertPool(),
		ClientAuth: s.optionalMTLSClientAuth(),
		MinVersion: tls.VersionTLS13,
		NextProtos: []string{"h2", "http/1.1"},
	}
	if sec.TLSClientAuth {
		tlsConfig.ClientAuth = tls.RequireAndVerifyClientCert
	}
	switch {
	case sec.TLSCertFile != "" || sec.TLSKeyFile != "":
		pair, err := tls.LoadX509KeyPair(sec.TLSCertFile, sec.TLSKeyFile)
		if err != nil {
			return nil, fmt.Errorf("load the configured API certificate for the sealed listeners: %w", err)
		}
		tlsConfig.Certificates = []tls.Certificate{pair}
	case s.generatedAPICertificateExists():
		// A restart: the API certificate this node's CA issued on an earlier
		// boot keeps serving, so a client that verified the API before the
		// node sealed still reaches it under the same name.
		pair, err := s.loadGeneratedAPICertificate()
		if err != nil {
			return nil, fmt.Errorf("the sealed listeners: %w", err)
		}
		tlsConfig.Certificates = []tls.Certificate{pair}
	case s.clusterEnrollment != nil:
		// First boot: the CA has issued no API certificate yet.
		// It is served only when a client that trusts the cluster anchors
		// can verify it for the unseal address.
		if err := s.checkEnrollmentCertificateForUnseal(); err != nil {
			return nil, err
		}
		tlsConfig.Certificates = []tls.Certificate{s.clusterEnrollment.certificate}
	default:
		return nil, errClusterCASealedNoListenerCredentials
	}
	// Without an operator API certificate the CA file is an output:
	// initializeCA writes the platform CA chain there, so what it holds now
	// may come from another cluster. Only an operator-provisioned CA file
	// is a client trust source; otherwise the authenticated enrollment
	// anchors are the client CAs.
	operatorTLS := sec.TLSCertFile != "" || sec.TLSKeyFile != ""
	if sec.TLSCAFile != "" && operatorTLS {
		caPEM, err := os.ReadFile(sec.TLSCAFile)
		if err != nil {
			return nil, fmt.Errorf("read the configured client CA for the sealed listeners: %w", err)
		}
		if caPEM != nil && !tlsConfig.ClientCAs.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("the configured client CA %s holds no certificate", sec.TLSCAFile)
		}
	}
	if s.clusterEnrollment != nil {
		for _, anchor := range s.clusterEnrollment.anchors {
			tlsConfig.ClientCAs.AddCert(anchor)
		}
	}
	return tlsConfig, nil
}

// generatedAPICertificatePaths returns the paths initializeCA writes the API
// certificate and key to when no TLS paths are configured.
func (s *Server) generatedAPICertificatePaths() (certFile, keyFile string) {
	certsDir := filepath.Join(s.config.Storage.DataDir, "certs")
	return filepath.Join(certsDir, "server.crt"), filepath.Join(certsDir, "server.key")
}

// generatedAPICertificateExists reports whether an earlier boot left the
// generated API certificate or key in the data directory. Either file is
// enough: a node whose generated pair is damaged or half missing refuses to
// start rather than serve another identity.
func (s *Server) generatedAPICertificateExists() bool {
	certFile, keyFile := s.generatedAPICertificatePaths()
	for _, path := range []string{certFile, keyFile} {
		if _, err := os.Lstat(path); err == nil || !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

// loadGeneratedAPICertificate loads the generated API certificate and key an
// earlier boot left in the data directory. An error names the file that
// cannot be read or parsed, or both files when they do not form a pair.
func (s *Server) loadGeneratedAPICertificate() (tls.Certificate, error) {
	certFile, keyFile := s.generatedAPICertificatePaths()
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("read the generated API certificate %s: %w", certFile, err)
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("read the generated API key %s: %w", keyFile, err)
	}
	if block, _ := pem.Decode(certPEM); block == nil || block.Type != "CERTIFICATE" {
		return tls.Certificate{}, fmt.Errorf("the generated API certificate %s holds no PEM certificate", certFile)
	}
	if block, _ := pem.Decode(keyPEM); block == nil {
		return tls.Certificate{}, fmt.Errorf("the generated API key %s holds no PEM key", keyFile)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load the generated API certificate %s and key %s: %w", certFile, keyFile, err)
	}
	return pair, nil
}

// checkEnrollmentCertificateForUnseal refuses the enrollment certificate as
// the sealed listeners' certificate unless it chains to the cluster trust
// anchors and its names cover the unseal address, which clients that verify
// the server name use to unseal. An unspecified address names no host, so
// only the chain is checked.
func (s *Server) checkEnrollmentCertificateForUnseal() error {
	certificate := s.clusterEnrollment.certificate
	leaf := certificate.Leaf
	if leaf == nil && len(certificate.Certificate) > 0 {
		parsed, err := x509.ParseCertificate(certificate.Certificate[0])
		if err != nil {
			return fmt.Errorf("%w: %w", errSealedListenerCertificateUnverifiable, err)
		}
		leaf = parsed
	}
	if leaf == nil {
		return errSealedListenerCertificateUnverifiable
	}
	host := s.config.Server.ResolveSealedBindHost()
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = s.config.Server.Host
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = ""
	}
	roots := x509.NewCertPool()
	for _, anchor := range s.clusterEnrollment.anchors {
		roots.AddCert(anchor)
	}
	intermediates := x509.NewCertPool()
	for _, cert := range s.clusterEnrollment.chain {
		intermediates.AddCert(cert)
	}
	// An unseal client verifies a server: the certificate must be good for
	// serverAuth, not merely for some usage.
	if _, err := leaf.Verify(x509.VerifyOptions{
		DNSName:       host,
		Roots:         roots,
		Intermediates: intermediates,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return fmt.Errorf("%w for %q: %w", errSealedListenerCertificateUnverifiable, host, err)
	}
	// With every bind host unspecified there is no address to check it
	// against: it must at least name a DNS name or IP a client can verify.
	if host == "" && len(leaf.DNSNames) == 0 && len(leaf.IPAddresses) == 0 {
		return fmt.Errorf("%w: the certificate names no DNS name or IP address", errSealedListenerCertificateUnverifiable)
	}
	return nil
}

// errSealedListenerCertificateUnverifiable refuses a first sealed boot whose
// enrollment certificate a client could not verify for the unseal address.
var errSealedListenerCertificateUnverifiable = errors.New("the cluster enrollment certificate cannot be verified for the unseal address " +
	"(server.sealed_bind_host): set security.tls_cert_file and security.tls_key_file to a certificate that covers it")

// sealedClusterCANode reports whether this server runs the cluster CA on a
// qrdb node that is still sealed.
func (s *Server) sealedClusterCANode() bool {
	if s.clusterCAConfig == nil || s.clusterCAKeyStrategy == nil {
		return false
	}
	node := s.getQRDBNode()
	return node != nil && node.IsSealed()
}

// errClusterCASealedNoListenerCredentials refuses a sealed cluster boot that
// has no enrollment credentials to serve the unseal listeners with.
var errClusterCASealedNoListenerCredentials = errors.New("the node is sealed and has no cluster enrollment credentials to serve the unseal listeners with")

// deferClusterCAUntilUnseal serves the sealed phase of a sealed cluster node
// with its enrollment credentials and defers the cluster CA to the unseal:
// the replicated CA shard is reachable only through the node's client, which
// a sealed node does not have. initialize runs initializeCA again once
// runSealedWindow has unsealed the node.
func (s *Server) deferClusterCAUntilUnseal() error {
	tlsConfig, err := s.sealedListenerTLS()
	if err != nil {
		return err
	}
	s.sealedTLSConfig = tlsConfig
	s.config.Security.TLSEnabled = true
	s.clusterCADeferred = true
	s.logger.Info("Node is sealed: the unseal listeners serve the cluster enrollment credentials; the cluster CA opens after unseal")
	return nil
}

// sealedWindowTLSConfig returns the TLS configuration the sealed-window
// listeners serve with: the sealed cluster node's own sealed configuration,
// else the runtime one initializeCA composed before the sealed window.
func (s *Server) sealedWindowTLSConfig() *tls.Config {
	if s.sealedTLSConfig != nil {
		return s.sealedTLSConfig
	}
	return s.serverTLSConfigRef()
}

// initializeDeferredClusterCA opens the cluster CA that
// deferClusterCAUntilUnseal deferred, once the node is unsealed, and binds
// the ceremony CA to it. It does nothing when nothing was deferred.
func (s *Server) initializeDeferredClusterCA() error {
	if !s.clusterCADeferred {
		return nil
	}
	// The node must be unsealed first; the CA stays deferred until then.
	if node := s.getQRDBNode(); node == nil || node.IsSealed() {
		return errClusterCANoQRDBNode
	}
	// The CA stays unsettled until the deferred run has bound it, so no
	// module reaches the CA in between; a failed run settles it as
	// initializeCA settles a CA that failed to open.
	if err := initializeCAFn(s); err != nil {
		s.clusterCADeferred = false
		s.caSettled.Store(true)
		return err
	}
	s.bindCeremonyCA()
	s.clusterCADeferred = false
	s.caSettled.Store(true)
	return nil
}

// initializeDeferredSecretRegistry builds the secret registry a sealed
// cluster node deferred in initializeCA, once the node is unsealed. It runs
// independently of the deferred cluster CA, so a node with an external CA or
// with TLS off gets its credential:// and kms:// resolvers too. A registry
// already built is kept.
func (s *Server) initializeDeferredSecretRegistry() {
	if !s.secretRegistryDeferred {
		return
	}
	if node := s.getQRDBNode(); node == nil || node.IsSealed() {
		return
	}
	s.secretRegistryDeferred = false
	if s.secretRegistry == nil {
		s.secretRegistry = s.buildSecretRegistry()
	}
}

// errClusterCAHierarchyNotAuthenticated refuses a cluster CA hierarchy that
// holds none of the trust anchors this node enrolled against: its root is not
// the cluster's.
var errClusterCAHierarchyNotAuthenticated = errors.New("the cluster CA hierarchy does not hold the trust anchor this node enrolled against")

// errClusterCAHierarchyConflict refuses an enrolled cluster CA certificate
// that differs from the one this node holds for the same identity.
var errClusterCAHierarchyConflict = errors.New("the cluster CA hierarchy differs from the certificates this node holds")

// errClusterCAStagedIncomplete refuses a staged cluster CA certificate set
// that lacks a configured certificate the store does not hold.
var errClusterCAStagedIncomplete = errors.New("the staged cluster CA certificate set lacks a configured certificate")

// caCertificates returns the CA certificates the cluster enrollment
// delivered: its trust anchors and the CA certificates of the enrollment
// certificate's chain (the cluster intermediate). The go-xkms cluster
// enrollment is their only source: QuicBaaS keeps no replicated copy of the
// hierarchy, so no node writes to the cluster before it serves enrollment.
func (m *clusterEnrollmentMaterial) caCertificates() []*x509.Certificate {
	if m == nil {
		return nil
	}
	out := append([]*x509.Certificate(nil), m.anchors...)
	return append(out, m.chain...)
}

// enrollmentAnchors returns the trust anchors this node enrolled against, or
// nil when it did not enroll through the cluster CA.
func (s *Server) enrollmentAnchors() []*x509.Certificate {
	if s.clusterEnrollment == nil {
		return nil
	}
	return s.clusterEnrollment.anchors
}

// adoptEnrolledClusterCAHierarchy puts the cluster CA hierarchy the node's
// enrollment delivered (candidates) into its certificate store, so a node
// that joined after the first one, which alone pre-staged the hierarchy,
// loads the established CA instead of refusing. It does nothing when the
// store already holds every configured certificate, or when the candidates
// lack one the store does not hold: start-up then decides on the store as it
// is.
//
// Every check runs before anything is written: a certificate the store
// already holds must be the candidate for its identity, the hierarchy must
// chain, hold a trust anchor the node enrolled against, and certify the
// signing keys the runtime keystore holds (verifySigners). A candidate that
// fails leaves the store as it was, so a corrected retry is not blocked by a
// certificate this node imported.
func adoptEnrolledClusterCAHierarchy(identities []xkmssdk.TrustedCAIdentity, candidates []*x509.Certificate, local xkmssdk.CertStore, anchors []*x509.Certificate, verifySigners func(map[string]*x509.Certificate) error) (bool, error) {
	return adoptClusterCAHierarchy(identities, candidates, local, anchors, verifySigners, false)
}

// adoptClusterCAHierarchy checks the candidate cluster CA certificates and
// stores those the node's certificate store lacks. Every check runs before
// the first write, and before the no-write return of a store that already
// holds the whole hierarchy: a candidate that differs from the certificate
// held for its identity is a conflict, whether or not anything would be
// written. complete requires the candidates to hold every configured
// certificate (a staged set); otherwise a candidate set that lacks one the
// store does not hold adopts nothing. A storage failure is returned.
func adoptClusterCAHierarchy(identities []xkmssdk.TrustedCAIdentity, candidates []*x509.Certificate, local xkmssdk.CertStore, anchors []*x509.Certificate, verifySigners func(map[string]*x509.Certificate) error, complete bool) (bool, error) {
	held := make(map[string]*x509.Certificate, len(identities))
	for i := range identities {
		cn := identities[i].Subject.CommonName
		cert, err := local.GetCertificate(cn)
		switch {
		case err == nil:
			held[cn] = cert
		case !isCertNotFound(err):
			return false, fmt.Errorf("look up the certificate of %q: %w", cn, err)
		}
	}
	byCN, err := clusterCACandidatesByCN(identities, candidates)
	if err != nil {
		return false, err
	}
	for i := range identities {
		cn := identities[i].Subject.CommonName
		if h, cand := held[cn], byCN[cn]; h != nil && cand != nil && !bytes.Equal(h.Raw, cand.Raw) {
			return false, fmt.Errorf("%w: %q", errClusterCAHierarchyConflict, cn)
		}
	}
	if len(held) == len(identities) {
		return false, nil
	}
	certs := make(map[string]*x509.Certificate, len(identities))
	for i := range identities {
		cn := identities[i].Subject.CommonName
		cand := byCN[cn]
		if cand == nil {
			if complete {
				return false, fmt.Errorf("%w: %q", errClusterCAStagedIncomplete, cn)
			}
			return false, nil
		}
		certs[cn] = cand
	}
	if err := (caStore{identities: identities}).verifyHierarchy(certs); err != nil {
		return false, fmt.Errorf("the cluster CA hierarchy: %w", err)
	}
	if len(anchors) > 0 && !holdsAnchor(certs, anchors) {
		return false, errClusterCAHierarchyNotAuthenticated
	}
	if verifySigners != nil {
		if err := verifySigners(certs); err != nil {
			return false, fmt.Errorf("the cluster CA hierarchy: %w", err)
		}
	}
	for i := range identities {
		cn := identities[i].Subject.CommonName
		if held[cn] != nil {
			continue
		}
		if err := local.StoreCertificate(certs[cn]); err != nil {
			return false, fmt.Errorf("store the certificate of %q: %w", cn, err)
		}
	}
	return true, nil
}

// clusterCACandidatesByCN returns the candidate CA certificates of the
// configured identities by common name. Two candidates with the same common
// name that differ are a conflict: neither is chosen over the other.
func clusterCACandidatesByCN(identities []xkmssdk.TrustedCAIdentity, candidates []*x509.Certificate) (map[string]*x509.Certificate, error) {
	configured := make(map[string]bool, len(identities))
	for i := range identities {
		configured[identities[i].Subject.CommonName] = true
	}
	byCN := make(map[string]*x509.Certificate, len(identities))
	for _, cert := range candidates {
		cn := cert.Subject.CommonName
		if !cert.IsCA || !configured[cn] {
			continue
		}
		if prev, dup := byCN[cn]; dup {
			if !bytes.Equal(prev.Raw, cert.Raw) {
				return nil, fmt.Errorf("%w: two certificates for %q", errClusterCAHierarchyConflict, cn)
			}
			continue
		}
		byCN[cn] = cert
	}
	return byCN, nil
}

// checkClusterCAAnchors checks the cluster CA hierarchy the node's store
// holds, however it got there (staged, enrolled, or kept from an earlier
// boot), against the trust anchors the node enrolled against: a coherent
// hierarchy restored from another cluster's backup is refused rather than
// adopted. A node that did not enroll (no anchors), or a store that holds
// none of the hierarchy, is left to loadOrCreateCA.
func checkClusterCAAnchors(identities []xkmssdk.TrustedCAIdentity, local xkmssdk.CertStore, anchors []*x509.Certificate) error {
	if len(anchors) == 0 {
		return nil
	}
	certs := make(map[string]*x509.Certificate, len(identities))
	for i := range identities {
		cn := identities[i].Subject.CommonName
		cert, err := local.GetCertificate(cn)
		switch {
		case err == nil:
			certs[cn] = cert
		case !isCertNotFound(err):
			return fmt.Errorf("look up the certificate of %q: %w", cn, err)
		}
	}
	if len(certs) == 0 || holdsAnchor(certs, anchors) {
		return nil
	}
	return errClusterCAHierarchyNotAuthenticated
}

// holdsAnchor reports whether one of the certificates is a trust anchor.
func holdsAnchor(certs map[string]*x509.Certificate, anchors []*x509.Certificate) bool {
	for _, cert := range certs {
		for _, anchor := range anchors {
			if anchor.Equal(cert) {
				return true
			}
		}
	}
	return false
}

// clusterCAHierarchyPrefix namespaces, in the replicated cluster CA shard,
// the cluster CA hierarchy the first node publishes: one PEM certificate per
// configured identity, keyed by its common name.
const clusterCAHierarchyPrefix = "cluster-ca-hierarchy/"

// errClusterCAShardIntermediateUnchained is the coded sentinel
// clusterCAShardIntermediateError unwraps to: a certificate of the cluster CA
// hierarchy read from the replicated shard does not chain to the root this
// node enrolled against.
var errClusterCAShardIntermediateUnchained = &dberrors.QBError{
	Code: dberrors.ErrConflict,
	Op:   "server.cluster_ca.join",
	Err:  errors.New("the cluster CA hierarchy in the replicated shard does not chain to the enrolled root"),
}

// clusterCAShardIntermediateError refuses a join whose replicated cluster CA
// hierarchy holds a certificate that does not chain to the enrolled root.
type clusterCAShardIntermediateError struct {
	// CommonName names the certificate that does not chain.
	CommonName string
	// Cause is the chain verification failure.
	Cause error
}

// Error implements error.
func (e *clusterCAShardIntermediateError) Error() string {
	return fmt.Sprintf("the cluster CA certificate %q in the replicated shard does not chain to the enrolled root: %v", e.CommonName, e.Cause)
}

// Unwrap returns errClusterCAShardIntermediateUnchained so callers can match
// the coded sentinel.
func (e *clusterCAShardIntermediateError) Unwrap() error {
	return errClusterCAShardIntermediateUnchained
}

// clusterCAHierarchyStorage returns the replicated storage the cluster CA
// hierarchy is published under.
func (s *Server) clusterCAHierarchyStorage() (xkmssdk.StorageBackend, error) {
	kv, err := s.clusterCAShardStorage()
	if err != nil {
		return nil, err
	}
	return xkmssdk.NewStoragePrefixBackend(kv, clusterCAHierarchyPrefix)
}

// publishClusterCAHierarchy writes the cluster CA hierarchy the node's
// certificate store holds into the replicated shard, so a node that joins
// later reads the cluster intermediate from it. It writes nothing unless the
// store holds every configured certificate; a certificate already published
// for an identity must be the one the store holds.
func (s *Server) publishClusterCAHierarchy(cs xkmssdk.CertStore, identities []xkmssdk.TrustedCAIdentity) error {
	certs := make(map[string]*x509.Certificate, len(identities))
	for i := range identities {
		cn := identities[i].Subject.CommonName
		cert, err := cs.GetCertificate(cn)
		switch {
		case err == nil:
			certs[cn] = cert
		case isCertNotFound(err):
			return nil
		default:
			return fmt.Errorf("look up the certificate of %q: %w", cn, err)
		}
	}
	shard, err := s.clusterCAHierarchyStorage()
	if err != nil {
		return err
	}
	ctx := context.Background()
	for i := range identities {
		cn := identities[i].Subject.CommonName
		want := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs[cn].Raw})
		held, getErr := shard.Get(ctx, cn)
		switch {
		case getErr == nil && bytes.Equal(held, want):
			continue
		case getErr == nil:
			return fmt.Errorf("%w: %q in the replicated shard", errClusterCAHierarchyConflict, cn)
		case !isCertNotFound(getErr) && !xkmssdk.IsNotFound(getErr):
			return fmt.Errorf("read the published certificate of %q: %w", cn, getErr)
		}
		if err := shard.Put(ctx, cn, want); err != nil {
			return fmt.Errorf("publish the certificate of %q: %w", cn, err)
		}
	}
	return nil
}

// shardClusterCAHierarchy reads the cluster CA hierarchy the first node
// published into the replicated shard and checks that every certificate that
// is not an enrolled anchor chains to one: a certificate that does not
// refuses the join with a clusterCAShardIntermediateError. Identities the
// shard does not hold are left out.
func (s *Server) shardClusterCAHierarchy(identities []xkmssdk.TrustedCAIdentity, anchors []*x509.Certificate) ([]*x509.Certificate, error) {
	shard, err := s.clusterCAHierarchyStorage()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	var certs []*x509.Certificate
	for i := range identities {
		cn := identities[i].Subject.CommonName
		data, getErr := shard.Get(ctx, cn)
		if getErr != nil {
			if isCertNotFound(getErr) || xkmssdk.IsNotFound(getErr) {
				continue
			}
			return nil, fmt.Errorf("read the published certificate of %q: %w", cn, getErr)
		}
		block, _ := pem.Decode(data)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, &clusterCAShardIntermediateError{CommonName: cn, Cause: errors.New("no PEM certificate")}
		}
		cert, parseErr := x509.ParseCertificate(block.Bytes)
		if parseErr != nil {
			return nil, &clusterCAShardIntermediateError{CommonName: cn, Cause: parseErr}
		}
		certs = append(certs, cert)
	}
	roots := x509.NewCertPool()
	for _, anchor := range anchors {
		roots.AddCert(anchor)
	}
	intermediates := x509.NewCertPool()
	for _, cert := range certs {
		intermediates.AddCert(cert)
	}
	for _, cert := range certs {
		if isAnchor(cert, anchors) {
			continue
		}
		if _, verifyErr := cert.Verify(x509.VerifyOptions{
			Roots:         roots,
			Intermediates: intermediates,
			KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
		}); verifyErr != nil {
			return nil, &clusterCAShardIntermediateError{CommonName: cert.Subject.CommonName, Cause: verifyErr}
		}
	}
	return certs, nil
}

// isAnchor reports whether cert is one of the anchors.
func isAnchor(cert *x509.Certificate, anchors []*x509.Certificate) bool {
	for _, anchor := range anchors {
		if anchor.Equal(cert) {
			return true
		}
	}
	return false
}
