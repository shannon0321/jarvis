package main

import (
	"encoding/json"
	"reflect"
	"time"
)

// Probe actual encoders, including Session's flattened hierarchy, with empty
// and populated records. Truncate recursive references at the first cycle.
func sample(t reflect.Type, stack map[reflect.Type]bool) reflect.Value {
	v := reflect.New(t).Elem()
	if stack[t] {
		return v
	}
	stack[t] = true
	defer delete(stack, t)
	switch t {
	case reflect.TypeFor[json.RawMessage]():
		v.SetBytes([]byte(`{"example":true}`))
		return v
	case reflect.TypeFor[time.Time]():
		v.Set(reflect.ValueOf(time.Unix(1, 0).UTC()))
		return v
	}
	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			if f.IsExported() {
				v.Field(i).Set(sample(f.Type, stack))
			}
		}
	case reflect.String:
		v.SetString("example")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1.5)
	case reflect.Slice:
		v.Set(reflect.Append(v, sample(t.Elem(), stack)))
	case reflect.Pointer:
		v.Set(reflect.New(t.Elem()))
		v.Elem().Set(sample(t.Elem(), stack))
	case reflect.Map:
		v.Set(reflect.MakeMap(t))
		v.SetMapIndex(sample(t.Key(), stack), sample(t.Elem(), stack))
	}
	return v
}
