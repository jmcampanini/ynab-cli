package fakeynab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// opt is a request field with the three states the API distinguishes:
// absent, null, and a value. A value of the wrong JSON type is recorded
// in wrongType rather than failing the decode, so decodeBody can name
// the field in its error.
type opt[T any] struct {
	null      bool
	set       bool
	v         T
	wrongType string
}

func (o *opt[T]) UnmarshalJSON(data []byte) error {
	o.set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.null = true
		return nil
	}
	err := json.Unmarshal(data, &o.v)
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field == "" {
		o.wrongType = typeErr.Value
		return nil
	}
	return err
}

func (o opt[T]) has() bool { return o.set && !o.null }

func (o opt[T]) pointer() *T {
	if !o.has() {
		return nil
	}
	v := o.v
	return &v
}

func (o opt[T]) receivedWrongType() string { return o.wrongType }

func (o opt[T]) value() any { return o.v }

// optional is what findWrongType needs from any opt.
type optional interface {
	receivedWrongType() string
	value() any
}

// decodeBody parses a JSON request body into dst, answering 400 for a
// missing or malformed body as the API does, and naming the field when
// a value has the wrong type.
func decodeBody(body []byte, dst any) *apiError {
	if len(bytes.TrimSpace(body)) == 0 {
		return badRequest("A request body is required")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return badRequest("%s must not be a JSON %s", typeErr.Field, typeErr.Value)
		}
		return badRequest("The request body is not valid JSON")
	}
	if field, got := findWrongType(reflect.ValueOf(dst), ""); field != "" {
		return badRequest("%s must not be a JSON %s", field, got)
	}
	return nil
}

// findWrongType walks a decoded body and returns the JSON path of the
// first optional field that received a value of the wrong type.
func findWrongType(v reflect.Value, path string) (string, string) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return findWrongType(v.Elem(), path)
		}
	case reflect.Slice:
		for i := range v.Len() {
			if field, got := findWrongType(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); field != "" {
				return field, got
			}
		}
	case reflect.Struct:
		if o, ok := v.Interface().(optional); ok {
			if got := o.receivedWrongType(); got != "" {
				return path, got
			}
			return findWrongType(reflect.ValueOf(o.value()), path)
		}
		for i := range v.NumField() {
			field := v.Type().Field(i)
			if !field.IsExported() {
				continue
			}
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if path != "" {
				name = path + "." + name
			}
			if found, got := findWrongType(v.Field(i), name); found != "" {
				return found, got
			}
		}
	}
	return "", ""
}

func parseDate(field, text string) (time.Time, *apiError) {
	parsed, err := time.Parse(time.DateOnly, text)
	if err != nil {
		return time.Time{}, badRequest("%s must be an ISO date such as 2016-12-30, got %q", field, text)
	}
	return parsed, nil
}

func checkLength(field string, value *string, limit int) *apiError {
	if value != nil && len([]rune(*value)) > limit {
		return badRequest("%s must be at most %d characters", field, limit)
	}
	return nil
}

var flagColors = map[string]bool{"red": true, "orange": true, "yellow": true, "green": true, "blue": true, "purple": true}

// flagValue maps a flag_color field to the stored color, where nil and
// the empty string both mean no flag.
func flagValue(field opt[string]) (*string, *apiError) {
	if !field.has() || field.v == "" {
		return nil, nil
	}
	if !flagColors[field.v] {
		return nil, badRequest("flag_color %q is not one of red, orange, yellow, green, blue, purple", field.v)
	}
	return ptr(field.v), nil
}

func clearedValue(field opt[string], fallback string) (string, *apiError) {
	if !field.has() {
		return fallback, nil
	}
	switch field.v {
	case clearedCleared, clearedUncleared, clearedReconciled:
		return field.v, nil
	}
	return "", badRequest("cleared %q is not one of cleared, uncleared, reconciled", field.v)
}
