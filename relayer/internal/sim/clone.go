package sim

import (
	"reflect"
	"sync"
	"unsafe"
)

// clone is a deep copy of a model's state, unexported fields included: a refused call restores it, as a throw
// reverts the state of a contract.
func clone[T any](v *T) *T {
	out := new(T)
	deepCopy(reflect.ValueOf(out).Elem(), reflect.ValueOf(v).Elem(), map[unsafe.Pointer]reflect.Value{})
	return out
}

var flat sync.Map // reflect.Type -> bool: holds no reference, so a plain assignment copies it

func isFlat(t reflect.Type) bool {
	if v, ok := flat.Load(t); ok {
		return v.(bool)
	}
	var r bool
	switch t.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
	case reflect.Array:
		r = isFlat(t.Elem())
	case reflect.Struct:
		r = true
		for i := 0; i < t.NumField(); i++ {
			r = r && isFlat(t.Field(i).Type)
		}
	default:
		r = true
	}
	flat.Store(t, r)
	return r
}

func exposed(v reflect.Value) reflect.Value {
	return reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem()
}

// deepCopy copies src into dst; both are addressable and exposed.
func deepCopy(dst, src reflect.Value, seen map[unsafe.Pointer]reflect.Value) {
	if isFlat(src.Type()) {
		dst.Set(src)
		return
	}
	switch src.Kind() {
	case reflect.Pointer:
		if src.IsNil() {
			return
		}
		p := src.UnsafePointer()
		n, ok := seen[p]
		if !ok || n.Type() != src.Type() {
			n = reflect.New(src.Type().Elem())
			seen[p] = n
			deepCopy(n.Elem(), src.Elem(), seen)
		}
		dst.Set(n)
	case reflect.Struct:
		for i := 0; i < src.NumField(); i++ {
			deepCopy(exposed(dst.Field(i)), exposed(src.Field(i)), seen)
		}
	case reflect.Array:
		for i := 0; i < src.Len(); i++ {
			deepCopy(dst.Index(i), src.Index(i), seen)
		}
	case reflect.Slice:
		if src.IsNil() {
			return
		}
		n := reflect.MakeSlice(src.Type(), src.Len(), src.Len())
		for i := 0; i < src.Len(); i++ {
			deepCopy(n.Index(i), src.Index(i), seen)
		}
		dst.Set(n)
	case reflect.Map:
		if src.IsNil() {
			return
		}
		n := reflect.MakeMapWithSize(src.Type(), src.Len())
		for it := src.MapRange(); it.Next(); {
			from := reflect.New(src.Type().Elem()).Elem()
			from.Set(it.Value())
			to := reflect.New(src.Type().Elem()).Elem()
			deepCopy(to, from, seen)
			n.SetMapIndex(it.Key(), to)
		}
		dst.Set(n)
	default:
		dst.Set(src)
	}
}
