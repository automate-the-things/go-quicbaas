package iam

import (
	"reflect"
	"testing"
)

// Neither double has a get or a delete for a code or a state, so the package stops compiling if an interface asks for one again.
var (
	_ TokenStorage = (*mockTokenStorage)(nil)
	_ StateStorage = (*errorStateStorage)(nil)
)

// TestConsumeOnce_TakeIsTheOnlyRead pins that the storage interfaces and their
// stores offer no way to read an authorization code or a login state without
// consuming it.
func TestConsumeOnce_TakeIsTheOnlyRead(t *testing.T) {
	removed := map[string]bool{
		"GetAuthCode":    true,
		"DeleteAuthCode": true,
		"GetState":       true,
		"DeleteState":    true,
	}
	takes := map[reflect.Type]string{
		reflect.TypeFor[*AuthCodeData](): "TakeAuthCode",
		reflect.TypeFor[*LoginState]():   "TakeState",
	}

	tests := []struct {
		typ  reflect.Type
		take string
	}{
		{reflect.TypeFor[TokenStorage](), "TakeAuthCode"},
		{reflect.TypeFor[*BackendStorage](), "TakeAuthCode"},
		{reflect.TypeFor[*MemoryStorage](), "TakeAuthCode"},
		{reflect.TypeFor[StateStorage](), "TakeState"},
		{reflect.TypeFor[*BackendStateStorage](), "TakeState"},
		{reflect.TypeFor[*MemoryStateStorage](), "TakeState"},
	}
	for _, tt := range tests {
		t.Run(tt.typ.String(), func(t *testing.T) {
			if _, ok := tt.typ.MethodByName(tt.take); !ok {
				t.Errorf("%s has no method %s", tt.typ, tt.take)
			}
			for i := range tt.typ.NumMethod() {
				method := tt.typ.Method(i)
				if removed[method.Name] {
					t.Errorf("%s has the method %s", tt.typ, method.Name)
				}
				for o := range method.Type.NumOut() {
					take, ok := takes[method.Type.Out(o)]
					if ok && method.Name != take {
						t.Errorf("%s.%s returns %s, which only %s may return",
							tt.typ, method.Name, method.Type.Out(o), take)
					}
				}
			}
		})
	}
}
