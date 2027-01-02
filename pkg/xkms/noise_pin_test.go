package xkms

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	xkbootstrap "github.com/jeremyhahn/go-xkms/sdk/go/bootstrap"
)

func TestCheckPinnedNoiseKey(t *testing.T) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	validP256 := hex.EncodeToString(priv.PublicKey().Bytes())
	validNK := strings.Repeat("11", 32)
	offCurve := "04" + strings.Repeat("22", 32) + strings.Repeat("33", 32)

	p256 := xkbootstrap.SuiteP256AESGCM
	nk := xkbootstrap.SuiteNoiseNK

	for _, tc := range []struct {
		name  string
		suite byte
		nk    string
		p256  string
		want  error
	}{
		{"no suite pinned", 0, "", "", nil},
		{"p256 missing key", p256, validNK, "", xkbootstrap.ErrSuiteKeyMissing},
		{"noise_nk missing key", nk, "", validP256, xkbootstrap.ErrSuiteKeyMissing},
		{"noise_nk not hex", nk, "zz", "", xkbootstrap.ErrSuiteKeyInvalid},
		{"noise_nk short", nk, "deadbeef", "", xkbootstrap.ErrSuiteKeyInvalid},
		{"p256 not hex", p256, "", "zz", xkbootstrap.ErrSuiteKeyInvalid},
		{"p256 compressed", p256, "", "02" + validP256[2:66], xkbootstrap.ErrSuiteKeyInvalid},
		{"p256 off curve", p256, "", offCurve, xkbootstrap.ErrSuiteKeyInvalid},
		{"p256 valid", p256, "", validP256, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckPinnedNoiseKey(tc.suite, tc.nk, tc.p256)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("CheckPinnedNoiseKey = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("CheckPinnedNoiseKey = %v, want %v", err, tc.want)
			}
			var suiteErr *xkbootstrap.SuiteError
			if !errors.As(err, &suiteErr) || suiteErr.Suite != tc.suite {
				t.Fatalf("CheckPinnedNoiseKey = %#v, want a SuiteError for suite %d", err, tc.suite)
			}
		})
	}

	t.Run("suite unavailable", func(t *testing.T) {
		orig := ensureNoiseSuiteAvailable
		t.Cleanup(func() { ensureNoiseSuiteAvailable = orig })
		ensureNoiseSuiteAvailable = func(byte) error { return xkbootstrap.ErrSuiteUnavailable }

		err := CheckPinnedNoiseKey(p256, "", validP256)
		if !errors.Is(err, xkbootstrap.ErrSuiteUnavailable) {
			t.Fatalf("CheckPinnedNoiseKey = %v, want ErrSuiteUnavailable", err)
		}
		if err := CheckPinnedNoiseKey(0, "", ""); err != nil {
			t.Fatalf("CheckPinnedNoiseKey(no suite) = %v, want nil", err)
		}
	})
}
