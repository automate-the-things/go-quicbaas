package processunit

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"sort"
)

const (
	// configDigestDomain separates the process configuration digest.
	configDigestDomain = "quicbaas-process-config/v1"
	// launchMeasurementTag opens a process launch measurement record.
	launchMeasurementTag = "quicbaas-process-launch/v1"
)

// configWriter writes length-prefixed fields so no two configurations
// encode to the same bytes.
type configWriter struct{ h hash.Hash }

func (w configWriter) str(s string) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(s)))
	w.h.Write(n[:])
	w.h.Write([]byte(s))
}

func (w configWriter) num(v int64) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(v))
	w.h.Write(n[:])
}

func (w configWriter) list(name string, items []string) {
	w.str(name)
	w.num(int64(len(items)))
	for _, s := range items {
		w.str(s)
	}
}

// ConfigDigest is the configuration hash of a process launch: binary path,
// command, args, env sorted by name, working dir and limits. The policy's
// fields are not in it; they are in the policy digest.
func ConfigDigest(l *Launch) string {
	h := sha256.New()
	h.Write([]byte(configDigestDomain))
	h.Write([]byte{0})
	w := configWriter{h: h}

	w.str("binary.path")
	w.str(l.Binary.Path)
	w.list("command", l.Command)
	w.list("args", l.Args)

	names := make([]string, 0, len(l.Env))
	for name := range l.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	w.str("env")
	w.num(int64(len(names)))
	for _, name := range names {
		w.str(name)
		w.str(l.Env[name])
	}

	w.str("workingDir")
	w.str(l.WorkingDir)
	w.str("limits")
	w.num(l.Limits.CPUMillis)
	w.num(l.Limits.MemoryBytes)
	w.num(l.Limits.Pids)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// LaunchMeasurement is the record a process launch is measured by: the tag,
// NUL, the binary digest, NUL, the configuration digest, NUL and the policy
// digest.
func LaunchMeasurement(l *Launch) []byte {
	var buf bytes.Buffer
	buf.WriteString(launchMeasurementTag)
	buf.WriteByte(0)
	buf.WriteString(l.Binary.Digest)
	buf.WriteByte(0)
	buf.WriteString(ConfigDigest(l))
	buf.WriteByte(0)
	buf.WriteString(l.PolicyDigest)
	return buf.Bytes()
}
