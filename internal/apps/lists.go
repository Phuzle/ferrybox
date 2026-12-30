package apps

import (
	"net/http"
	"reflect"

	"github.com/Phuzle/ferrybox/internal/api"
)

// WriteJSON is api.WriteJSON for every Apps answer, with each list that is
// nil sent as [] (T-116 must 3): the screens never meet null for a list.
func WriteJSON(w http.ResponseWriter, code int, v any) {
	api.WriteJSON(w, code, Lists(v))
}

// Lists gives a copy of v in which every nil slice, at any depth, is an
// empty one. v itself is not changed. Byte slices are left: JSON writes
// them as text.
func Lists(v any) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	out := lists(rv)
	if !out.IsValid() {
		return v
	}
	return out.Interface()
}

func lists(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		p := reflect.New(v.Type().Elem())
		p.Elem().Set(lists(v.Elem()))
		return p
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(lists(v.Elem()))
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := range v.NumField() {
			if f := out.Field(i); f.CanSet() {
				f.Set(lists(v.Field(i)))
			}
		}
		return out
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(lists(v.Index(i)))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(lists(v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			out.SetMapIndex(it.Key(), lists(it.Value()))
		}
		return out
	}
	return v
}
