package api

import (
	"encoding/json"
	"reflect"
)

// withEmptyLists returns a deep copy of v (through its JSON) in which every
// nil slice and map is empty. The schemas declare lists non-nullable
// (huma.DefaultArrayNullable is false), so a response carrying null for an
// empty list (a plan whose clone or decoder left it nil) was refused, 422
// "expected array", when a client saved back exactly what it was given: the
// page's Save failed whatever was edited. On a copy that cannot be
// encoded and decoded again v is returned unchanged.
func withEmptyLists[T any](v T) T {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out T
	if json.Unmarshal(b, &out) != nil {
		return v
	}
	fillEmpty(reflect.ValueOf(&out).Elem())
	return out
}

// fillEmpty makes the nil slices and maps under v empty, in place. Byte
// slices (json.RawMessage) are left alone: an empty one is not JSON.
func fillEmpty(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			fillEmpty(v.Elem())
		}
	case reflect.Struct:
		t := v.Type()
		for i := range v.NumField() {
			if t.Field(i).IsExported() {
				fillEmpty(v.Field(i))
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		if v.IsNil() {
			if v.CanSet() {
				v.Set(reflect.MakeSlice(v.Type(), 0, 0))
			}
			return
		}
		for i := range v.Len() {
			fillEmpty(v.Index(i))
		}
	case reflect.Map:
		if v.IsNil() {
			if v.CanSet() {
				v.Set(reflect.MakeMap(v.Type()))
			}
			return
		}
		for _, k := range v.MapKeys() {
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(v.MapIndex(k))
			fillEmpty(e)
			v.SetMapIndex(k, e)
		}
	}
}
