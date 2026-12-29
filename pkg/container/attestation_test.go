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

package container

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"sort"
	"sync"
	"testing"

	"github.com/google/go-tpm/tpm2"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
)

// =============================================================================
// Fake host TPM
// =============================================================================
//
// The Tier 1 / Tier 2 tests run against an in-memory TPM that implements the
// same three primitives go-xkms *tpm2.TPM2 exposes. This keeps them fast and
// host-clean: no swtpm process, no /dev/tpm0, no state written anywhere. The
// PCR arithmetic below is the real TPM extend rule — newPCR = H(oldPCR ||
// digest) — so a measured-launch measurement is verified against a value a
// real TPM would have produced.

type fakeHostTPM struct {
	mu sync.Mutex

	// bank is the algorithm name ReadPCRs reports. Real go-xkms reports
	// "SHA256"; the default here is the lowercase spelling a ContainerSpec
	// uses, and TestTPMAttestingRuntime_Attest_BankMatching drives both.
	bank string

	// quoteBank is the bank named inside the signed PCR selection. It
	// defaults to bank; setting it differently models a TPM whose quote
	// covers a bank the read did not supply.
	quoteBank string

	// iakBank is the bank the attestation key's hash algorithm names. It
	// defaults to bank.
	iakBank string

	pcrs map[uint32][]byte

	// ak signs every quote. Its certificate chains to the ak-root the
	// test's Verifier endorses, so the appraisal judges a genuine signature.
	ak *attestationtest.AttestationKey

	quoteErr  error
	extendErr error
	readErr   error
	iakErr    error

	iakAttrsErr error

	// tamperPCRDigest corrupts the pcrDigest inside the signed body, so the
	// signed evidence and the PCR read disagree — the exact condition the
	// quote binding exists to catch.
	tamperPCRDigest bool

	// tamperNonce replaces the quote's qualifying data with a stale value,
	// modelling a replayed quote.
	tamperNonce bool

	// corruptQuoteBody replaces the signed body with bytes that are not a
	// TPMS_ATTEST structure at all.
	corruptQuoteBody bool

	// eventLog is the boot event log every quote carries; nil means none.
	eventLog []byte

	quoteCalls  int
	extendCalls int
	lastQuoted  []uint
	lastNonce   []byte
}

// =============================================================================
// TPMS_ATTEST synthesis
// =============================================================================
//
// The runtime now verifies the PCR read against the pcrDigest inside the
// signed quote body, so the fake TPM has to produce a real TPMS_ATTEST /
// TPMS_QUOTE_INFO structure rather than a placeholder string. The encoder
// below is the TPM 2.0 wire layout go-xkms ParseTPMSAttest consumes; keeping
// it in the test means the production path is exercised against bytes a TPM
// would actually emit.

const (
	// tpmGeneratedMagic is TPM_GENERATED_VALUE (0xFF || "TCG").
	tpmGeneratedMagic = 0xff544347

	// tpmSTAttestQuoteType is TPM_ST_ATTEST_QUOTE.
	tpmSTAttestQuoteType = 0x8018

	// pcrBitmapBytes covers PCR 0-23, the TCG PC Client register range.
	pcrBitmapBytes = 3
)

// testSelection is one bank's worth of a quote's TPML_PCR_SELECTION.
type testSelection struct {
	bank    string
	indices []uint32
}

// encodeTPMSAttest builds the signed body of a TPM2_Quote over indices in
// bank, committing to pcrDigest and carrying nonce as qualifying data.
func encodeTPMSAttest(t *testing.T, nonce []byte, bank string, indices []uint32, pcrDigest []byte) []byte {
	t.Helper()
	return encodeTPMSAttestSelections(t, nonce, []testSelection{{bank: bank, indices: indices}}, pcrDigest)
}

// encodeTPMSAttestSelections is the general form: a quote may select registers
// across several banks, and the pcrDigest then covers them in selection order.
func encodeTPMSAttestSelections(t *testing.T, nonce []byte, selections []testSelection, pcrDigest []byte) []byte {
	t.Helper()

	var buf bytes.Buffer
	writeUint32 := func(v uint32) {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v)
		buf.Write(b[:])
	}
	writeUint16 := func(v uint16) {
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], v)
		buf.Write(b[:])
	}
	writeSized := func(b []byte) {
		writeUint16(uint16(len(b)))
		buf.Write(b)
	}

	writeUint32(tpmGeneratedMagic)
	writeUint16(tpmSTAttestQuoteType)
	writeSized([]byte("qualified-signer"))
	writeSized(nonce)

	// TPMS_CLOCK_INFO: clock, resetCount, restartCount, safe.
	var clock [8]byte
	binary.BigEndian.PutUint64(clock[:], 1234)
	buf.Write(clock[:])
	writeUint32(1) // resetCount
	writeUint32(0) // restartCount
	buf.WriteByte(1)

	// firmwareVersion
	var firmware [8]byte
	binary.BigEndian.PutUint64(firmware[:], 0xdeadbeef)
	buf.Write(firmware[:])

	writeUint32(uint32(len(selections)))
	for _, selection := range selections {
		algID, err := xkmssdk.ParsePCRBankAlgID(selection.bank)
		if err != nil {
			t.Fatalf("ParsePCRBankAlgID(%q): %v", selection.bank, err)
		}
		writeUint16(uint16(algID))
		buf.WriteByte(pcrBitmapBytes)
		bitmap := make([]byte, pcrBitmapBytes)
		for _, index := range selection.indices {
			bitmap[index/8] |= 1 << (index % 8)
		}
		buf.Write(bitmap)
	}

	writeSized(pcrDigest)

	return buf.Bytes()
}

// quotePCRDigest reproduces the TPM's pcrDigest: the bank hash over the
// selected PCR values concatenated in ascending index order.
func quotePCRDigest(t *testing.T, bank string, values [][]byte) []byte {
	t.Helper()

	hash, err := xkmssdk.ParsePCRBankCryptoHash(bank)
	if err != nil {
		t.Fatalf("ParsePCRBankCryptoHash(%q): %v", bank, err)
	}
	h := hash.New()
	for _, value := range values {
		h.Write(value)
	}
	return h.Sum(nil)
}

// setPCR seeds a PCR with an exact value, standing in for a host that booted
// into a particular firmware and kernel state.
func (f *fakeHostTPM) setPCR(index uint32, value []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pcrs[index] = append([]byte(nil), value...)
}

// pcr returns the current value of a PCR, zero-initialised on first read the
// way a real PCR is at reset.
func (f *fakeHostTPM) pcr(index uint32) []byte {
	if v, ok := f.pcrs[index]; ok {
		return v
	}
	zero := make([]byte, sha256.Size)
	f.pcrs[index] = zero
	return zero
}

// quote is the fake TPM's quote path. It takes a *testing.T because a
// synthesized TPMS_ATTEST is only meaningful when the encoding succeeds, and a
// silent encoding failure would weaken every test that depends on it.
func (f *fakeHostTPM) quote(t *testing.T, pcrs []uint, nonce []byte) (xkmssdk.Quote, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.quoteCalls++
	f.lastQuoted = append([]uint(nil), pcrs...)
	f.lastNonce = append([]byte(nil), nonce...)
	if f.quoteErr != nil {
		return xkmssdk.Quote{}, f.quoteErr
	}

	indices := make([]uint32, 0, len(pcrs))
	for _, index := range pcrs {
		indices = append(indices, uint32(index))
	}
	sort.Slice(indices, func(i, j int) bool { return indices[i] < indices[j] })

	values := make([][]byte, 0, len(indices))
	for _, index := range indices {
		values = append(values, f.pcr(index))
	}

	bank := f.signedBank()
	digest := quotePCRDigest(t, bank, values)
	if f.tamperPCRDigest {
		digest[0] ^= 0xFF
	}

	quotedNonce := nonce
	if f.tamperNonce {
		quotedNonce = []byte("a-stale-nonce-from-an-earlier-quote")
	}

	quoted := encodeTPMSAttest(t, quotedNonce, bank, indices, digest)
	if f.corruptQuoteBody {
		quoted = []byte("tpms-attest")
	}

	if f.ak == nil {
		t.Fatal("fakeHostTPM has no attestation key: build the runtime with newAttestingTestRuntime")
	}
	signature, err := attestationtest.SignAttest(f.ak, quoted)
	if err != nil {
		t.Fatalf("SignAttest: %v", err)
	}

	// No event log unless a test sets one: the Verifier skips an absent
	// log, and a placeholder would be appraised as forged.
	return xkmssdk.Quote{
		Quoted:    quoted,
		Signature: signature,
		Nonce:     nonce,
		EventLog:  f.eventLog,
	}, nil
}

// IAKCertificate returns the certificate of the key that signs the quotes.
func (f *fakeHostTPM) IAKCertificate() (*x509.Certificate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.iakErr != nil {
		return nil, f.iakErr
	}
	if f.ak == nil {
		return nil, errors.New("fakeHostTPM has no attestation key")
	}
	return f.ak.Certificate, nil
}

// signedBank is the bank named inside the signed selection.
// IAKAttributes reports the attestation key's hash algorithm. It names the
// TPM's bank, as go-xkms does, unless iakBank overrides it.
func (f *fakeHostTPM) IAKAttributes() (*xkmssdk.KeyAttributes, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.iakAttrsErr != nil {
		return nil, f.iakAttrsErr
	}
	bank := f.iakBank
	if bank == "" {
		bank = f.bank
	}
	alg, err := xkmssdk.ParsePCRBankAlgID(bank)
	if err != nil {
		return nil, err
	}
	return &xkmssdk.KeyAttributes{TPMAttributes: &xkmssdk.TPMAttributes{HashAlg: tpm2.TPMIAlgHash(alg)}}, nil
}

func (f *fakeHostTPM) signedBank() string {
	if f.quoteBank != "" {
		return f.quoteBank
	}
	return f.bank
}

// Quote satisfies HostTPM. It is only reachable through boundHostTPM, which
// supplies the *testing.T the encoder needs; calling it directly is a test
// wiring mistake and says so rather than producing an unverifiable quote.
func (f *fakeHostTPM) Quote(pcrs []uint, nonce []byte) (xkmssdk.Quote, error) {
	return xkmssdk.Quote{}, errors.New("fakeHostTPM must be wrapped with newBoundHostTPM to produce a signed quote")
}

func (f *fakeHostTPM) ReadPCRs(pcrList []uint) ([]xkmssdk.PCRBank, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return nil, f.readErr
	}
	bank := xkmssdk.PCRBank{Algorithm: f.bank}
	for _, index := range pcrList {
		bank.PCRs = append(bank.PCRs, xkmssdk.PCR{
			ID:    int32(index),
			Value: append([]byte(nil), f.pcr(uint32(index))...),
		})
	}
	return []xkmssdk.PCRBank{bank}, nil
}

func (f *fakeHostTPM) ExtendPCR(pcrIndex int, hashAlg string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.extendCalls++
	if f.extendErr != nil {
		return f.extendErr
	}
	digest := sha256.Sum256(data)
	current := f.pcr(uint32(pcrIndex))
	next := sha256.Sum256(append(append([]byte(nil), current...), digest[:]...))
	f.pcrs[uint32(pcrIndex)] = next[:]
	return nil
}

// expectedExtend replays the TPM extend rule so a test can assert the PCR the
// runtime produced matches what the measurement implies.
func expectedExtend(current, data []byte) []byte {
	digest := sha256.Sum256(data)
	next := sha256.Sum256(append(append([]byte(nil), current...), digest[:]...))
	return next[:]
}

// TestPCRBankName proves the TPM algorithm ID in a signed selection maps back
// to the bank name go-xkms reports, using go-xkms's own mapping in both
// directions.
func TestPCRBankName(t *testing.T) {
	t.Run("EverySupportedBankRoundTrips", func(t *testing.T) {
		for _, bank := range supportedPCRBankNames {
			algID, err := xkmssdk.ParsePCRBankAlgID(bank)
			if err != nil {
				t.Fatalf("ParsePCRBankAlgID(%q): %v", bank, err)
			}
			got, err := PCRBankName(uint16(algID))
			if err != nil {
				t.Fatalf("PCRBankName(0x%04x): %v", uint16(algID), err)
			}
			if got != bank {
				t.Fatalf("PCRBankName(0x%04x) = %q, want %q", uint16(algID), got, bank)
			}
		}
	})

	t.Run("UnknownAlgorithmIsRejected", func(t *testing.T) {
		if _, err := PCRBankName(0x0099); !errors.Is(err, ErrPCRBankUnavailable) {
			t.Fatalf("error %v does not wrap ErrPCRBankUnavailable", err)
		}
	})
}
