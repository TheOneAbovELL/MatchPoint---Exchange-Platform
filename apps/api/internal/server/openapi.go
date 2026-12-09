package server

import (
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"matchpoint/apps/api/internal/httpx"
)

// The OpenAPI document is generated from the same route table the server
// registers, and its schemas from the same Go types the handlers use, so it
// cannot drift from the implementation.

type schemas struct{ components map[string]any }

var timeType = reflect.TypeOf(time.Time{})

func typeName(t reflect.Type) string {
	name := t.Name()
	// Generic types: "List[matchpoint/.../views.Order]" becomes "OrderList".
	if open := strings.IndexByte(name, '['); open >= 0 {
		inner := strings.TrimSuffix(name[open+1:], "]")
		return inner[strings.LastIndexByte(inner, '.')+1:] + name[:open]
	}
	pkg := t.PkgPath()[strings.LastIndexByte(t.PkgPath(), '/')+1:]
	// Several packages have a "List" or "Status"; qualify those.
	switch name {
	case "List", "Status", "Summary", "Metrics", "Recovery":
		return strings.ToUpper(pkg[:1]) + pkg[1:] + name
	}
	return name
}

func (s *schemas) of(t reflect.Type) map[string]any {
	switch {
	case t == timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case t.Kind() == reflect.Pointer:
		return s.of(t.Elem())
	case t.Kind() == reflect.Bool:
		return map[string]any{"type": "boolean"}
	case t.Kind() == reflect.String:
		return map[string]any{"type": "string"}
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64:
		return map[string]any{"type": "integer", "format": "int64"}
	case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
		return map[string]any{"type": "number"}
	case t.Kind() == reflect.Slice:
		return map[string]any{"type": "array", "items": s.of(t.Elem())}
	case t.Kind() == reflect.Struct:
		name := typeName(t)
		if _, done := s.components[name]; !done {
			s.components[name] = nil // placeholder against recursion
			properties := map[string]any{}
			required := []string{}
			for i := 0; i < t.NumField(); i++ {
				field := t.Field(i)
				tag := field.Tag.Get("json")
				if !field.IsExported() || tag == "-" {
					continue
				}
				key, options, _ := strings.Cut(tag, ",")
				if key == "" {
					key = field.Name
				}
				schema := s.of(field.Type)
				if enum := field.Tag.Get("enum"); enum != "" {
					schema = map[string]any{"type": "string", "enum": strings.Split(enum, ",")}
				}
				properties[key] = schema
				if !strings.Contains(options, "omitempty") {
					required = append(required, key)
				}
			}
			object := map[string]any{"type": "object", "properties": properties}
			if len(required) > 0 {
				object["required"] = required
			}
			s.components[name] = object
		}
		return map[string]any{"$ref": "#/components/schemas/" + name}
	default:
		return map[string]any{}
	}
}

var pathParam = regexp.MustCompile(`\{([a-zA-Z]+)\}`)

func content(schema map[string]any) map[string]any {
	return map[string]any{"application/json": map[string]any{"schema": schema}}
}

// OpenAPI builds the OpenAPI 3.0 document for the given routes.
func OpenAPI(routes []httpx.Route) map[string]any {
	s := &schemas{components: map[string]any{
		"Error": map[string]any{"type": "object", "required": []string{"error", "requestId"}, "properties": map[string]any{
			"requestId": map[string]any{"type": "string"},
			"error": map[string]any{"type": "object", "required": []string{"code", "message"}, "properties": map[string]any{
				"code": map[string]any{"type": "string"}, "message": map[string]any{"type": "string"}, "details": map[string]any{},
			}},
		}},
	}}
	paths := map[string]any{}
	for _, route := range routes {
		parameters := []any{}
		for _, match := range pathParam.FindAllStringSubmatch(route.Path, -1) {
			parameters = append(parameters, map[string]any{"name": match[1], "in": "path", "required": true,
				"schema": map[string]any{"type": "string"}})
		}
		query := route.Query
		if route.Paginated {
			query = append(query, httpx.Query{Name: "limit", Description: "page size, 1-200, default 50"},
				httpx.Query{Name: "before", Description: "nextCursor from the previous page"})
		}
		for _, q := range query {
			parameters = append(parameters, map[string]any{"name": q.Name, "in": "query", "description": q.Description,
				"schema": map[string]any{"type": "string"}})
		}
		if route.Idempotent {
			parameters = append(parameters, map[string]any{"name": "Idempotency-Key", "in": "header",
				"description": "Repeating a request with the same key returns the original outcome. Generated if absent.",
				"schema":      map[string]any{"type": "string", "maxLength": 128}})
		}

		success := map[string]any{"description": "success"}
		if route.Response != nil {
			success["content"] = content(s.of(reflect.TypeOf(route.Response)))
		}
		responses := map[string]any{strconv.Itoa(route.Status): success}

		failures := append([]*httpx.Error{httpx.ErrRateLimited}, route.Errors...)
		if route.Access != httpx.Public {
			failures = append(failures, httpx.ErrUnauthenticated)
		}
		if route.Access == httpx.Admin {
			failures = append(failures, httpx.ErrForbidden)
		}
		if route.Request != nil {
			failures = append(failures, httpx.ErrInvalidRequest, httpx.ErrPayloadTooLarge, httpx.ErrUnsupportedMedia)
		}
		codes := map[int]map[string]bool{}
		for _, failure := range failures {
			if codes[failure.Status] == nil {
				codes[failure.Status] = map[string]bool{}
			}
			codes[failure.Status][failure.Code] = true
		}
		for status, set := range codes {
			names := make([]string, 0, len(set))
			for name := range set {
				names = append(names, name)
			}
			sort.Strings(names)
			responses[strconv.Itoa(status)] = map[string]any{"description": strings.Join(names, ", "),
				"content": content(map[string]any{"$ref": "#/components/schemas/Error"})}
		}

		operation := map[string]any{"tags": []string{route.Tag}, "summary": route.Summary, "responses": responses}
		if route.Description != "" {
			operation["description"] = route.Description
		}
		if len(parameters) > 0 {
			operation["parameters"] = parameters
		}
		if route.Request != nil {
			operation["requestBody"] = map[string]any{"required": true, "content": content(s.of(reflect.TypeOf(route.Request)))}
		}
		if route.Access != httpx.Public {
			operation["security"] = []any{map[string]any{"bearer": []any{}}}
		}
		if route.Access == httpx.Admin {
			operation["x-required-role"] = "admin"
		}
		item, _ := paths[route.Path].(map[string]any)
		if item == nil {
			item = map[string]any{}
			paths[route.Path] = item
		}
		item[strings.ToLower(route.Method)] = operation
	}
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{"title": "MatchPoint API", "version": "1.0.0",
			"description": "Simulated exchange. All prices and cash amounts are integers in cents of a fictional currency. " +
				"Live updates are delivered over the WebSocket at /api/v1/ws (see API_REFERENCE.md)."},
		"paths": paths,
		"components": map[string]any{"schemas": s.components,
			"securitySchemes": map[string]any{"bearer": map[string]any{"type": "http", "scheme": "bearer"}}},
	}
}
