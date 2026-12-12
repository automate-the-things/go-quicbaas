package serviceplane

import "context"

// slotKey keys the A/B slot a grant is made for in a context.
type slotKey struct{}

// WithSlot answers ctx carrying the A/B slot the grants made under it are
// for; empty is the instance Deploy launched. The name grant registers the
// name for that slot's instance, so a switch moves the name.
func WithSlot(ctx context.Context, slot string) context.Context {
	return context.WithValue(ctx, slotKey{}, slot)
}

// SlotOf answers the slot WithSlot put in ctx, or empty.
func SlotOf(ctx context.Context) string {
	s, _ := ctx.Value(slotKey{}).(string)
	return s
}

// SlotHost is the host, relative to the operator domain, at which the
// instance of m in slot runs: <name>.<tenant> for the deployed instance
// (slot "") and <slot>.<name>.<tenant> otherwise. Callers append "." and the
// domain. The launcher serves a slot instance at this host under the
// operator domain, and the name grant registers the active slot's host, so
// resolving the name routes to the active slot. A service host has two
// labels before the domain and a slot host three, so they never collide.
func SlotHost(m *Manifest, slot string) string {
	if slot == "" {
		return m.Name + "." + m.Tenant
	}
	return slot + "." + m.Name + "." + m.Tenant
}
