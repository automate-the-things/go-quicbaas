// Copyright (c) 2026 Automate The Things, LLC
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

//go:build integration

package nodepackage

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// clusterRootDir is the root that starts three members from three calls of
// the node module.
const clusterRootDir = "test/integration/node-package/testdata/cluster"

// clusterMembers are the node numbers of the cluster the root starts.
var clusterMembers = []string{"1", "2", "3"}

// TestNodePackage_ModuleClusterOfThree: three containers of the released image,
// started from three calls of the node module that get the same member list,
// form one cluster. Each member starts sealed, and the members are unsealed
// together over the API; a value written on one member is read on the two
// others, on every transport.
func TestNodePackage_ModuleClusterOfThree(t *testing.T) {
	requireGate(t)
	requireTofu(t)
	image := buildReleasedImage(t)
	prefix := "quicbaas-node-package-cluster-" + strconv.FormatInt(time.Now().UnixNano(), 36)

	ca, certs, keys, identities := newRaftCertificates(t, prefix)
	root := copyClusterRoot(t, map[string]string{
		"name":                  prefix,
		"image":                 image,
		"trust_domain":          trustDomain,
		"member_identities":     jsonText(t, identities),
		"raft_ca_pem":           ca,
		"raft_certificates_pem": jsonText(t, certs),
		"raft_private_keys_pem": jsonText(t, keys),
	})
	root.run(t, "init")

	members := make([]*node, 0, len(clusterMembers))
	for _, id := range clusterMembers {
		n := newContainerNode()
		n.container = prefix + "-" + id
		members = append(members, n)
	}
	t.Cleanup(func() {
		for _, n := range members {
			n.dumpContainerLog(t)
		}
		root.destroyCluster(t, prefix)
	})
	root.run(t, "apply", "-auto-approve")
	for _, n := range members {
		n.watchContainer()
	}

	// The operator unseals the members together over the API, and waits for no
	// member before it turns to the next: a member boots in full as soon as its
	// barrier is open, and that boot ends the process when it finds no Raft
	// leader, which takes a majority of unsealed members.
	unsealTogether(t, members, client{home: "/tmp"})

	// First boot issues the administrator's certificate on the member that
	// claims it; the administrator presents that certificate to every member.
	writer := firstBootMember(t, members)
	for _, n := range members {
		if n != writer {
			n.takeAdminCertificate(t, writer)
		}
	}

	for _, transport := range transports {
		t.Run(transport, func(t *testing.T) {
			writer.login(t, transport)
			writer.roundTrip(t, transport)
			for _, n := range members {
				if n == writer {
					continue
				}
				n.login(t, transport)
				n.readReplicated(t, transport, writer.container)
			}
		})
	}
}

// copyClusterRoot copies the module and the cluster root into a new
// directory, at the paths they have in the repository, and returns the root.
// vars travel in the environment, so that no key is in an argument or a file.
func copyClusterRoot(t *testing.T, vars map[string]string) *tofuDir {
	t.Helper()
	program := requireTofu(t)
	work := t.TempDir()
	repo := filepath.Join("..", "..", "..")
	for _, from := range []string{moduleDir, clusterRootDir} {
		if err := os.CopyFS(filepath.Join(work, from), os.DirFS(filepath.Join(repo, from))); err != nil {
			t.Fatalf("copy %s: %v", from, err)
		}
	}
	env := append(os.Environ(), "TF_IN_AUTOMATION=1", "TF_INPUT=0", "TF_DATA_DIR="+t.TempDir())
	for name, value := range vars {
		env = append(env, "TF_VAR_"+name+"="+value)
	}
	return &tofuDir{program: program, dir: filepath.Join(work, clusterRootDir), env: env}
}

// destroyCluster removes what the cluster root made and fails the test when
// something of it is left. What is left is then removed without tofu.
func (d *tofuDir) destroyCluster(t *testing.T, prefix string) {
	t.Helper()
	if out, err := d.try("destroy", "-auto-approve"); err != nil {
		t.Errorf("tofu destroy: %v\noutput:\n%s", err, out)
	}
	if out := docker(t, dockerTimeout, "ps", "--all", "--quiet", "--filter", "name="+prefix); out != "" {
		t.Errorf("tofu destroy left the containers %s", out)
		docker(t, dockerTimeout, append([]string{"rm", "--force", "--volumes"}, strings.Fields(out)...)...)
	}
	if out := docker(t, dockerTimeout, "volume", "ls", "--quiet", "--filter", "name="+prefix); out != "" {
		t.Errorf("tofu destroy left the volumes %s", out)
		docker(t, dockerTimeout, append([]string{"volume", "rm", "--force"}, strings.Fields(out)...)...)
	}
	if out := docker(t, dockerTimeout, "network", "ls", "--quiet", "--filter", "name="+prefix); out != "" {
		t.Errorf("tofu destroy left the network %s", out)
		docker(t, dockerTimeout, append([]string{"network", "rm"}, strings.Fields(out)...)...)
	}
}

// Where unsealTogether places the two PIN files in a member's container.
const (
	memberSOPINFile   = "/tmp/so-pin"
	memberUserPINFile = "/tmp/user-pin"
)

// barrierStep is what a sealed member needs next from its operator.
type barrierStep string

const (
	stepNone   barrierStep = "none"
	stepInit   barrierStep = "init"
	stepUnseal barrierStep = "unseal"
)

// nextBarrierStep is the step that opens a barrier with status st: none for an
// open one, init for one that was never initialised, unseal for the others.
func nextBarrierStep(st barrierStatus) barrierStep {
	switch {
	case !st.Sealed:
		return stepNone
	case !st.initialized():
		return stepInit
	default:
		return stepUnseal
	}
}

// unsealTogether opens the system barrier of every member over gRPC, as the
// operator of a fully sealed cluster must: an unsealed member that finds no
// Raft leader within seconds exits, and a leader needs a majority of unsealed
// members. It works in rounds that ask each member once and wait for none, up
// to the first start deadline. A member is asked nothing more once its barrier
// is open, because a booted member refuses an anonymous caller.
func unsealTogether(t *testing.T, members []*node, operator client) {
	t.Helper()
	// Every copy is made before the first init, so that none delays a member
	// while another one already looks for a leader.
	for _, n := range members {
		n.copyIn(t, testSOPin, memberSOPINFile)
		n.copyIn(t, testUserPin, memberUserPINFile)
	}
	deadline := time.Now().Add(firstStartTimeout)
	pending := members
	for {
		for _, n := range members {
			select {
			case <-n.done:
				t.Fatalf("unseal the members together: %s: quicbaasd exited: %v", n.container, n.waitErr)
			default:
			}
		}
		var sealed []*node
		var failures []string
		for _, n := range pending {
			if out, err := n.openBarrierOnce(t, operator); err != nil {
				sealed = append(sealed, n)
				failures = append(failures, fmt.Sprintf("%s: %v\noutput:\n%s", n.container, err, out))
			}
		}
		if len(sealed) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("unseal the members together: %d of %d not unsealed within %s:\n%s",
				len(sealed), len(members), firstStartTimeout, strings.Join(failures, "\n"))
		}
		pending = sealed
		time.Sleep(retryInterval)
	}
}

// openBarrierOnce reads the member's barrier status and takes the one step
// that opens it. It retries nothing; no error means the barrier is open.
func (n *node) openBarrierOnce(t *testing.T, operator client) (string, error) {
	t.Helper()
	if err := n.stat(n.caPath()); err != nil {
		return "", err
	}
	out, err := n.cli(t, operator, "grpc", "barrier", "status", "--output", "json")
	if err != nil {
		return out, fmt.Errorf("barrier status: %w", err)
	}
	start := strings.Index(out, "{")
	if start < 0 {
		return out, errors.New("no JSON object in the barrier status")
	}
	var st barrierStatus
	if err := json.Unmarshal([]byte(out[start:]), &st); err != nil {
		return out, fmt.Errorf("decode the barrier status: %w", err)
	}
	step := nextBarrierStep(st)
	switch step {
	case stepInit:
		out, err = n.cli(t, operator, "grpc", "barrier", "init",
			"--barrier-strategy", "passphrase", "--passphrase", testPassphrase,
			"--so-pin-file", memberSOPINFile, "--user-pin-file", memberUserPINFile)
	case stepUnseal:
		out, err = n.cli(t, operator, "grpc", "barrier", "unseal", "--passphrase", testPassphrase)
	}
	if err != nil {
		return out, fmt.Errorf("barrier %s: %w", step, err)
	}
	return out, nil
}

// firstBootMember waits for the administrator's certificate that first boot
// issues after the unseal, and returns the member that holds it.
func firstBootMember(t *testing.T, members []*node) *node {
	t.Helper()
	var holder *node
	members[0].eventually(t, "first boot issues the administrator's certificate on a member", func() (string, error) {
		var missing []string
		for _, n := range members {
			if err := n.stat(n.adminCert()); err != nil {
				missing = append(missing, err.Error())
				continue
			}
			holder = n
			return "", nil
		}
		return strings.Join(missing, "\n"), errors.New("no member holds the administrator's certificate")
	})
	return holder
}

// takeAdminCertificate places the administrator's certificate and key that
// first boot issued on from, at the same paths on n, where the CLI in n's
// container reads them.
func (n *node) takeAdminCertificate(t *testing.T, from *node) {
	t.Helper()
	docker(t, dockerTimeout, "exec", n.container, "mkdir", "-p", filepath.Dir(n.adminCert()))
	for _, path := range []string{n.adminCert(), n.adminKey()} {
		content := docker(t, dockerTimeout, "exec", from.container, "cat", path)
		n.copyIn(t, content+"\n", path)
	}
}

// readReplicated reads over transport the value the writer wrote over it, and
// waits for it up to the first start deadline: it reaches this member through
// the cluster.
func (n *node) readReplicated(t *testing.T, transport, writer string) {
	t.Helper()
	key, value := storedValue(transport)
	n.eventually(t, fmt.Sprintf("%s reads over %s the value written on %s", n.container, transport, writer), func() (string, error) {
		out, err := n.cli(t, n.admin(), transport, "data", "get", "nodepackage", key, "--output", "json")
		if err != nil {
			return out, err
		}
		if !strings.Contains(strings.ReplaceAll(out, `\"`, `"`), value) && !strings.Contains(out, base64Std(value)) {
			return out, fmt.Errorf("not the value written: %s", value)
		}
		return out, nil
	})
}

// newRaftCertificates makes a CA and, for each member, a Raft certificate for
// its host name (prefix, a dash and its number) under it. It returns the PEM
// text of the CA, of each certificate and of each key, and each member's
// identity, spki:<sha256 of the certificate's public key>, by node number.
func newRaftCertificates(t *testing.T, prefix string) (ca string, certs, keys, identities map[string]string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the Raft CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "node-package Raft CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(2 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create the Raft CA certificate: %v", err)
	}
	text := func(kind string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	certs, keys, identities = map[string]string{}, map[string]string{}, map[string]string{}
	for i, id := range clusterMembers {
		host := prefix + "-" + id
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate the Raft key of %s: %v", host, err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(int64(i) + 2),
			Subject:      pkix.Name{CommonName: host},
			NotBefore:    caTemplate.NotBefore,
			NotAfter:     caTemplate.NotAfter,
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
			DNSNames:     []string{host},
		}
		der, err := x509.CreateCertificate(rand.Reader, template, caTemplate, &key.PublicKey, caKey)
		if err != nil {
			t.Fatalf("create the Raft certificate of %s: %v", host, err)
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatalf("encode the Raft key of %s: %v", host, err)
		}
		parsed, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatalf("parse the Raft certificate of %s: %v", host, err)
		}
		digest := sha256.Sum256(parsed.RawSubjectPublicKeyInfo)
		certs[id] = text("CERTIFICATE", der)
		keys[id] = text("EC PRIVATE KEY", keyDER)
		identities[id] = "spki:" + hex.EncodeToString(digest[:])
	}
	return text("CERTIFICATE", caDER), certs, keys, identities
}

// jsonText is v as JSON, which OpenTofu reads as the value of a map variable.
func jsonText(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode %T: %v", v, err)
	}
	return string(data)
}
