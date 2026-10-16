package report

import (
	"encoding/json"
	"reflect"
	"strings"

	"github.com/ygrip/jendral/internal/errs"
)

// Project returns selected JSON fields from a resource. For list responses,
// fields select each builds item and pagination remains available.
func Project(data any, fields []string, list bool) (any, error) {
	if len(fields) == 0 {
		return data, nil
	}
	itemType := reflect.TypeOf(data)
	if list {
		builds, ok := jsonField(itemType, "builds")
		if !ok || indirect(builds).Kind() != reflect.Slice {
			return nil, errs.InvalidArgument("fields projection is unavailable")
		}
		itemType = indirect(builds).Elem()
	}
	paths, err := validatePaths(itemType, fields)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "encode fields projection", err)
	}
	var source map[string]any
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "decode fields projection", err)
	}
	if !list {
		return projectMap(source, paths), nil
	}
	values, _ := source["builds"].([]any)
	items := make([]any, 0, len(values))
	for _, value := range values {
		item, ok := value.(map[string]any)
		if !ok {
			return nil, errs.New(errs.Runtime, "LOCAL_RUNTIME_ERROR", "decode build fields projection")
		}
		items = append(items, projectMap(item, paths))
	}
	return map[string]any{"builds": items, "nextCursor": source["nextCursor"]}, nil
}

func validatePaths(root reflect.Type, fields []string) ([][]string, error) {
	paths := make([][]string, 0, len(fields))
	seen := map[string]struct{}{}
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			return nil, errs.InvalidArgument("field must not be empty")
		}
		if _, ok := seen[field]; ok {
			return nil, errs.InvalidArgument("duplicate field: " + field)
		}
		seen[field] = struct{}{}
		path := strings.Split(field, ".")
		typ := root
		for _, part := range path {
			if part == "" {
				return nil, errs.InvalidArgument("invalid field: " + field)
			}
			var ok bool
			typ, ok = jsonField(typ, part)
			if !ok {
				return nil, errs.InvalidArgument("unknown field: " + field)
			}
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func jsonField(typ reflect.Type, name string) (reflect.Type, bool) {
	typ = indirect(typ)
	if typ.Kind() != reflect.Struct {
		return nil, false
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		tag := strings.Split(field.Tag.Get("json"), ",")[0]
		if tag == "-" {
			continue
		}
		if tag == "" {
			tag = field.Name
		}
		if tag == name {
			return field.Type, true
		}
		if field.Anonymous {
			if nested, ok := jsonField(field.Type, name); ok {
				return nested, true
			}
		}
	}
	return nil, false
}

func indirect(typ reflect.Type) reflect.Type {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	return typ
}

func projectMap(source map[string]any, paths [][]string) map[string]any {
	result := map[string]any{}
	for _, path := range paths {
		value, ok := valueAt(source, path)
		if ok {
			setAt(result, path, value)
		}
	}
	return result
}

func valueAt(source map[string]any, path []string) (any, bool) {
	var value any = source
	for _, part := range path {
		object, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		value, ok = object[part]
		if !ok {
			return nil, false
		}
	}
	return value, true
}

func setAt(target map[string]any, path []string, value any) {
	current := target
	for _, part := range path[:len(path)-1] {
		next, ok := current[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
	current[path[len(path)-1]] = value
}
