package descriptor

// APIVersion is the platform's API group and its first version (§1, §2).
// Every built-in kind is served at it.
const APIVersion = "quicbaas/v1"

// The built-in kind names (§2). A name is served only once the row that
// builds its kind has registered it.
const (
	KindService  = "Service"
	KindJob      = "Job"
	KindPolicy   = "Policy"
	KindVolume   = "Volume"
	KindExposure = "Exposure"
)

// maxDepth is the deepest nesting of objects and lists a document may have.
const maxDepth = 64

// maxNodes is the most values a document may hold once its YAML aliases are
// expanded.
const maxNodes = 100_000
