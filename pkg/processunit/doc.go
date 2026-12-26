// Package processunit models the unit class `process`: a signed host
// binary run as a unit, confined by its signed policy and measured at
// launch.
//
// A process unit names its binary by absolute path and digest; the launch
// is refused when the file does not match. Its capabilities, seccomp
// profile, uid and gid come only from the unit's signed policy, and a
// template that asks for more than the policy grants is refused at
// admission. The launch measurement binds the binary digest, the
// configuration digest and the policy digest.
package processunit
