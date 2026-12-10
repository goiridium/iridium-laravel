package laravelrules

import "reflect"

// copyByName copies src into dst: a value of an assignable type as it is, a
// number into another number type, and otherwise field by field of the same
// Go name (structs), element by element (slices and arrays), through
// pointers. What has no counterpart is left as it was.
func copyByName(dst, src reflect.Value) {
	if !src.IsValid() || !dst.CanSet() {
		return
	}
	switch {
	case src.Type().AssignableTo(dst.Type()):
		dst.Set(src)
		return
	case isNumber(src.Kind()) && isNumber(dst.Kind()):
		dst.Set(src.Convert(dst.Type()))
		return
	}
	switch {
	case src.Kind() == reflect.Pointer:
		if !src.IsNil() {
			copyByName(dst, src.Elem())
		}
	case dst.Kind() == reflect.Pointer:
		target := reflect.New(dst.Type().Elem())
		copyByName(target.Elem(), src)
		dst.Set(target)
	case src.Kind() == reflect.Struct && dst.Kind() == reflect.Struct:
		for i := range dst.NumField() {
			field := dst.Type().Field(i)
			if !field.IsExported() {
				continue
			}
			if from := src.FieldByName(field.Name); from.IsValid() {
				copyByName(dst.Field(i), from)
			}
		}
	case src.Kind() == reflect.Slice && dst.Kind() == reflect.Slice:
		if src.IsNil() {
			return
		}
		out := reflect.MakeSlice(dst.Type(), src.Len(), src.Len())
		for i := range src.Len() {
			copyByName(out.Index(i), src.Index(i))
		}
		dst.Set(out)
	case src.Kind() == reflect.Array && dst.Kind() == reflect.Array:
		for i := range min(src.Len(), dst.Len()) {
			copyByName(dst.Index(i), src.Index(i))
		}
	}
}

func isNumber(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}
