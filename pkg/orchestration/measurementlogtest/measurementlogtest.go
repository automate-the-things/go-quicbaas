// Package measurementlogtest is test support for the node measurement log:
// it builds chained logs for fixtures outside a running node. It is not part
// of the production API and must not be imported by non-test code.
package measurementlogtest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// chainDomain is the domain separator of the measurement-log hash chain; it
// must match the one orchestration.VerifyMeasurementLog checks.
const chainDomain = "quicbaas-measurement-log/v1"

// ChainMeasurementLog returns a copy of entries numbered from 0 and chained
// as a node's log chains them. It does not judge the entries.
func ChainMeasurementLog(entries []orchestration.MeasurementLogEntry) []orchestration.MeasurementLogEntry {
	out := make([]orchestration.MeasurementLogEntry, len(entries))
	prev := make([]byte, sha256.Size)
	for i, e := range entries {
		e.Sequence = uint64(i)
		e.Measurement = append([]byte(nil), e.Measurement...)
		e.Base = append([]byte(nil), e.Base...)
		chain := chainDigest(prev, &e)
		e.Chain = hex.EncodeToString(chain)
		out[i] = e
		prev = chain
	}
	return out
}

// chainDigest computes an entry's Chain from the previous Chain, with the
// same domain and field order as the node's log.
func chainDigest(prev []byte, e *orchestration.MeasurementLogEntry) []byte {
	h := sha256.New()
	h.Write([]byte(chainDomain))
	h.Write([]byte{0})
	h.Write(prev)
	for _, field := range []string{
		fmt.Sprintf("%d", e.Sequence), e.Kind, hex.EncodeToString(e.Base), e.Image, e.ImageDigest, e.ConfigDigest,
		e.PolicyDigest, e.TrustLabel, e.AllowUnsigned, fmt.Sprintf("%d", e.PCR), e.Bank,
	} {
		h.Write([]byte{0})
		h.Write([]byte(field))
	}
	h.Write([]byte{0})
	h.Write(e.Measurement)
	return h.Sum(nil)
}
