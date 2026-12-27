// Package descriptor is the native descriptor engine of SPEC row
// native-descriptor (docs/native-descriptor/engineering.md): a tenant's
// signed descriptor set is verified, parsed through the kind registry,
// validated, stored as the tenant's desired state, compared with what is
// stored for a diff and pruned of what the set no longer declares.
//
// The kind set is a registry, never a closed list: a built-in kind and a
// registered kind take the same parse, apply, diff and prune path, and a
// document of an unregistered kind is refused with an
// UnregisteredKindError naming the kind.
//
// A descriptor is applied only as a signed document. The signature is a
// DSSE envelope whose payload type carries the signature scheme, so the
// scheme is an identified parameter inside what is signed; a verifier
// refuses a scheme outside the tenant's policy.
//
// Every stored object records its writer class; apply writes and prune
// removes only objects of class descriptor, and a document naming an object
// another class manages is refused with a WriterClassError.
//
// The package links no Kubernetes code.
package descriptor
