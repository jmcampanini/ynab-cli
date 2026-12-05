package fakeynab

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

// opt is a request field with the three states the API distinguishes:
// absent, null, and a value.
type opt[T any] struct {
	null bool
	set  bool
	v    T
}

func (o *opt[T]) UnmarshalJSON(data []byte) error {
	o.set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.null = true
		return nil
	}
	return json.Unmarshal(data, &o.v)
}

func (o opt[T]) has() bool { return o.set && !o.null }

func (o opt[T]) pointer() *T {
	if !o.has() {
		return nil
	}
	v := o.v
	return &v
}

// decodeBody parses a JSON request body into dst, answering 400 for a
// missing or malformed body as the API does.
func decodeBody(body []byte, dst any) *apiError {
	if len(bytes.TrimSpace(body)) == 0 {
		return badRequest("A request body is required")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return badRequest("%s has an invalid type", typeErr.Field)
		}
		return badRequest("The request body is not valid JSON")
	}
	return nil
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
