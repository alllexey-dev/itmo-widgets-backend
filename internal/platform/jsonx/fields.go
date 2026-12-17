package jsonx

import (
	"reflect"
	"strings"
	"sync"
)

type field struct {
	name     string
	index    []int
	omitNull bool
	required bool
}

var fieldCache sync.Map // reflect.Type -> []field

// fieldsOf lists the JSON fields of a struct type in declaration order. An embedded struct without a `json` tag
// contributes its fields in place.
func fieldsOf(t reflect.Type) []field {
	if cached, ok := fieldCache.Load(t); ok {
		return cached.([]field)
	}
	fields := collectFields(t, nil)
	fieldCache.Store(t, fields)
	return fields
}

func collectFields(t reflect.Type, prefix []int) []field {
	var out []field
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		tag, tagged := sf.Tag.Lookup("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		index := append(append([]int{}, prefix...), i)
		if sf.Anonymous && !tagged {
			ft := sf.Type
			if ft.Kind() == reflect.Struct {
				out = append(out, collectFields(ft, index)...)
				continue
			}
		}
		if !sf.IsExported() {
			continue
		}
		if name == "" {
			name = sf.Name
		}
		f := field{name: name, index: index}
		for _, opt := range strings.Split(sf.Tag.Get("jsonx"), ",") {
			switch strings.TrimSpace(opt) {
			case "omitnull":
				f.omitNull = true
			case "required":
				f.required = true
			}
		}
		out = append(out, f)
	}
	return out
}
