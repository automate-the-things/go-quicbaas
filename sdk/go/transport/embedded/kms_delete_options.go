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

package embedded

import (
	"math"
	"reflect"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// kmsDeleteOptions reads the pending window and the force of a KMS delete
// request of any struct type. An absent or nil field is 0 and false. A field
// that cannot be read is refused, not dropped: without its window the request
// would destroy a key the caller asked to keep for a time.
func kmsDeleteOptions(op string, req interface{}) (days int, force bool, err error) {
	if field := kmsDeleteField(req, "PendingWindowDays"); field.IsValid() {
		// A float64 holds every number of the int32 range exactly.
		n := math.NaN()
		switch {
		case field.CanInt():
			n = float64(field.Int())
		case field.CanUint():
			n = float64(field.Uint())
		case field.CanFloat():
			n = field.Float()
		}
		if n != math.Trunc(n) || n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false, errors.NewInvalidInput(op,
				"PendingWindowDays is not a whole number of days from -2147483648 to 2147483647; nothing was sent")
		}
		days = int(n)
	}
	if field := kmsDeleteField(req, "Force"); field.IsValid() {
		if field.Kind() != reflect.Bool {
			return 0, false, errors.NewInvalidInput(op, "Force is not a bool; nothing was sent")
		}
		force = field.Bool()
	}
	return days, force, nil
}

// kmsDeleteField returns the value of the named field of a struct behind any
// pointers, or the zero Value for a field that is absent or nil.
func kmsDeleteField(req interface{}, name string) reflect.Value {
	v := kmsDeleteValue(reflect.ValueOf(req))
	if v.Kind() != reflect.Struct {
		return reflect.Value{}
	}
	return kmsDeleteValue(v.FieldByName(name))
}

// kmsDeleteValue follows pointers and interfaces. The Elem of a nil one is the
// zero Value.
func kmsDeleteValue(v reflect.Value) reflect.Value {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	return v
}
