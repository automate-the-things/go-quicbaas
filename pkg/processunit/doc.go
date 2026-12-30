// Package processunit models the unit class `process`: a signed host
// binary run as a unit, confined by its signed policy and measured at
// launch.
//
// A process unit names its binary by absolute path and digest; the launch
// is refused when the file does not match. Its capabilities, seccomp
// profile, uid and gid, paths, network and the right to hand over processes
// come only from the unit's policy, and a template that asks for more than
// the policy grants is refused at admission. The launch measurement binds
// the binary digest, the configuration digest and the policy digest.
//
// The policy is a document of kind process-unit of the policy engine
// (package policy). The engine verifies its signature before Evaluator sees
// it, and Evaluator takes documents of the system tenant only.
package processunit
