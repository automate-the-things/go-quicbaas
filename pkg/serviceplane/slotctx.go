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
