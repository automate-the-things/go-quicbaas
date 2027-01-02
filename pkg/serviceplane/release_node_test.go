package serviceplane

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

type recordingStager struct{ staged []*Release }

func (s *recordingStager) StageNode(_ context.Context, rel *Release) error {
	s.staged = append(s.staged, rel)
	return nil
}

func nodeUpgradeFixture(t *testing.T, kind ReleaseKind) (NodeUpgrader, *recordingStager, *SignedRelease) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := SignRelease(&Release{
		Kind:         kind,
		Version:      "v2",
		Manifest:     *validManifest(),
		PolicyDigest: "sha256:" + strings.Repeat("cd", 32),
		Provenance:   "slsa://registry.example.internal/node",
	}, "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	stager := &recordingStager{}
	return NodeUpgrader{Verifier: Keyring{"k1": pub}, Stager: stager}, stager, sr
}

func TestUpgradeNode_StagesAVerifiedReleaseNode(t *testing.T) {
	u, stager, sr := nodeUpgradeFixture(t, ReleaseNode)
	rel, err := u.UpgradeNode(callertest.APIContext(), sr)
	if err != nil {
		t.Fatalf("UpgradeNode: %v", err)
	}
	if rel.Kind != ReleaseNode || rel.Signed == nil || rel.Signed.KeyID != "k1" {
		t.Fatalf("release = %+v, want a node release carrying its envelope", rel)
	}
	if len(stager.staged) != 1 || stager.staged[0] != rel {
		t.Fatalf("staged %d releases, want the verified one", len(stager.staged))
	}
}

func TestUpgradeNode_RefusesATamperedReleaseNodeBeforeStaging(t *testing.T) {
	u, stager, sr := nodeUpgradeFixture(t, ReleaseNode)
	sr.Payload = []byte(strings.Replace(string(sr.Payload), `"v2"`, `"v3"`, 1))
	_, err := u.UpgradeNode(callertest.APIContext(), sr)
	var sigErr *SignatureError
	if !errors.As(err, &sigErr) {
		t.Fatalf("UpgradeNode: %v, want a SignatureError", err)
	}
	if len(stager.staged) != 0 {
		t.Fatal("a tampered release was staged")
	}
}

func TestUpgradeNode_RefusesAServiceRelease(t *testing.T) {
	u, stager, sr := nodeUpgradeFixture(t, ReleaseService)
	_, err := u.UpgradeNode(callertest.APIContext(), sr)
	var relErr *ReleaseError
	if !errors.As(err, &relErr) || relErr.Field != "kind" {
		t.Fatalf("UpgradeNode: %v, want a kind ReleaseError", err)
	}
	if len(stager.staged) != 0 {
		t.Fatal("a service release was staged as a node upgrade")
	}
}

func TestUpgradeNode_RefusesWithoutAVerifier(t *testing.T) {
	_, stager, sr := nodeUpgradeFixture(t, ReleaseNode)
	if _, err := (NodeUpgrader{Stager: stager}).UpgradeNode(callertest.APIContext(), sr); err == nil {
		t.Fatal("an upgrader with no verifier staged a release")
	}
	if len(stager.staged) != 0 {
		t.Fatal("staged without a verifier")
	}
}
