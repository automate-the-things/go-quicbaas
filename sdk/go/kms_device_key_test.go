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

package quicbaas

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"path/filepath"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	tfw "github.com/jeremyhahn/trusted-firmware/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/xkms"
)

// deviceAliasPage is how many alias-certificate bytes one ATTEST_CERT page
// carries.
const deviceAliasPage = 60

// sdkFakeDevice is a trusted-firmware secure-element device on the far end of
// an in-memory pipe: it answers CAPS with the attest feature, serves its alias
// certificate page by page and its DeviceID public point.
type sdkFakeDevice struct {
	host, dev net.Conn
	cert      []byte
	point     []byte
}

func newSDKFakeDevice(t *testing.T, cert, point []byte) *sdkFakeDevice {
	t.Helper()
	host, dev := net.Pipe()
	f := &sdkFakeDevice{host: host, dev: dev, cert: cert, point: point}
	go f.serve()
	t.Cleanup(func() { _ = dev.Close(); _ = host.Close() })
	return f
}

func sdkFakeCaps() []byte {
	p := make([]byte, 16)
	p[0], p[1] = 2, 0
	p[2], p[3], p[4] = 0, 2, 0
	p[5] = 1
	p[6] = 22
	p[7] = 8
	p[8] = tfw.MaxPayload
	p[9] = byte(tfw.CryptoSecureElement)
	binary.LittleEndian.PutUint32(p[10:14], tfw.FeatureAttest)
	binary.LittleEndian.PutUint16(p[14:16], uint16(tfw.AlgECDSAP256SHA256))
	return p
}

func (f *sdkFakeDevice) answer(fr tfw.Frame) (tfw.Status, []byte) {
	switch {
	case fr.Cmd() == tfw.CmdCaps:
		return tfw.StatusOK, sdkFakeCaps()
	case fr.Cmd() == tfw.CmdAttestCert:
		page := 0
		switch len(fr.Payload) {
		case 32:
		case 1:
			page = int(fr.Payload[0])
		default:
			return tfw.StatusErrBadArgc, nil
		}
		start := page * deviceAliasPage
		if start >= len(f.cert) {
			return tfw.StatusErrRange, nil
		}
		end := min(start+deviceAliasPage, len(f.cert))
		out := []byte{byte(page), 0, 0}
		binary.LittleEndian.PutUint16(out[1:3], uint16(len(f.cert)))
		return tfw.StatusOK, append(out, f.cert[start:end]...)
	case fr.Cmd() == tfw.CmdProvPubKey && bytes.Equal(fr.Payload, []byte{tfw.SlotDeviceID}):
		return tfw.StatusOK, f.point
	default:
		return tfw.Status(1), nil
	}
}

func (f *sdkFakeDevice) serve() {
	var buf []byte
	tmp := make([]byte, 256)
	for {
		n, err := f.dev.Read(tmp)
		if err != nil {
			return
		}
		buf = append(buf, tmp[:n]...)
		for {
			fr, used, derr := tfw.Decode(buf)
			if derr != nil || used == 0 {
				break
			}
			buf = buf[used:]
			st, payload := f.answer(fr)
			resp, eerr := tfw.EncodeResponse(fr.Seq, fr.Cmd(), st, payload)
			if eerr != nil {
				return
			}
			if _, werr := f.dev.Write(resp); werr != nil {
				return
			}
		}
	}
}

// mintDeviceAlias mints what a genuine device holds: a P-256 DeviceID key
// with its self-signed certificate and an alias certificate it signed that
// carries nonce in its tcg-dice-UCCS-evidence extension. It returns the alias
// DER, the DeviceID point as the 64-byte X||Y the element sends, and the
// DeviceID public key.
func mintDeviceAlias(t *testing.T, nonce []byte) (der, point []byte, devPub *ecdsa.PublicKey) {
	t.Helper()
	devKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the DeviceID key: %v", err)
	}
	aliasKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the alias key: %v", err)
	}
	notBefore := time.Now().Add(-time.Hour)
	notAfter := notBefore.Add(24 * time.Hour)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ag DeviceID"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &devKey.PublicKey, devKey)
	if err != nil {
		t.Fatalf("mint the DeviceID certificate: %v", err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse the DeviceID certificate: %v", err)
	}
	ext, err := xkmssdk.DICECreateUccsEvidenceExtension(&xkmssdk.DICEClaimsSet{Nonce: nonce})
	if err != nil {
		t.Fatalf("DICECreateUccsEvidenceExtension: %v", err)
	}
	aliasTmpl := &x509.Certificate{
		SerialNumber:    big.NewInt(2),
		Subject:         pkix.Name{CommonName: "ag Alias"},
		NotBefore:       notBefore,
		NotAfter:        notAfter,
		ExtraExtensions: []pkix.Extension{ext},
	}
	der, err = x509.CreateCertificate(rand.Reader, aliasTmpl, ca, &aliasKey.PublicKey, devKey)
	if err != nil {
		t.Fatalf("mint the alias certificate: %v", err)
	}
	k, err := devKey.PublicKey.ECDH()
	if err != nil {
		t.Fatalf("ECDH: %v", err)
	}
	return der, k.Bytes()[1:], &devKey.PublicKey
}

// startDeviceBackedServer starts a QuicBaaS server through the SDK alone, the
// way go-trusted-platform embeds it: KMSBackendAVR configured, the device
// transport composed with SetAVRPortOpener.
func startDeviceBackedServer(t *testing.T, dev *sdkFakeDevice) {
	t.Helper()
	var opened string
	SetAVRPortOpener(func(path string, _ int) (io.ReadWriteCloser, error) {
		opened = path
		return dev.host, nil
	})
	t.Cleanup(func() { SetAVRPortOpener(nil) })

	cfg := TestServerConfig()
	cfg.Logging.Level = "error"
	cfg.Server.Embedded = true
	dir := t.TempDir()
	cfg.Storage.DataDir = filepath.Join(dir, "data")
	cfg.Storage.WALDir = filepath.Join(dir, "wal")
	cfg.KMS = DefaultKMSConfig()
	cfg.KMS.Enabled = true
	cfg.KMS.Backend = KMSBackendAVR
	cfg.KMS.AVR = KMSAVRConfig{Device: "/dev/ttyTFW0", RequestTimeout: 2 * time.Second}

	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	if opened != "/dev/ttyTFW0" {
		t.Fatalf("the composition opened %q, want the configured /dev/ttyTFW0", opened)
	}
}

// TestDeviceBackedKey_ReachedThroughSDK proves the consumer path of the
// hardware-backend-composition row: an application that imports only the
// QuicBaaS SDK (as go-trusted-platform does) configures the trusted-firmware
// device backend, supplies the transport, starts the server and reaches the
// device-backed DeviceID key through the SDK's go-xkms surface: the device's
// attestation comes back signed by that key.
func TestDeviceBackedKey_ReachedThroughSDK(t *testing.T) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	der, point, devPub := mintDeviceAlias(t, nonce)
	startDeviceBackedServer(t, newSDKFakeDevice(t, der, point))

	svc, err := xkms.Get()
	if err != nil {
		t.Fatalf("xkms.Get: %v", err)
	}
	resp, err := svc.AttestKey(context.Background(), &xkms.AttestKeyRequest{
		Backend: string(KMSBackendAVR),
		KeyID:   "avr-device-id",
		Nonce:   nonce,
	})
	if err != nil {
		t.Fatalf("AttestKey on the device-backed key = %v, want nil", err)
	}
	if resp.Backend != string(KMSBackendAVR) {
		t.Fatalf("Backend = %q, want %q", resp.Backend, KMSBackendAVR)
	}
	if len(resp.CertificateChain) != 1 || !bytes.Equal(resp.CertificateChain[0], der) {
		t.Fatal("CertificateChain is not the device's alias certificate")
	}
	if !bytes.Equal(resp.Nonce, nonce) {
		t.Fatalf("Nonce = %x, want %x", resp.Nonce, nonce)
	}
	digest := sha256.Sum256(resp.AttestationData)
	if !ecdsa.VerifyASN1(devPub, digest[:], resp.Signature) {
		t.Fatal("the attestation does not verify with the device's DeviceID key")
	}
}
