package fakeynab

import (
	"fmt"
	"net/http"
)

// apiError is a failure answered with the API's error envelope:
// {"error":{"id":"404.2","name":"resource_not_found","detail":"..."}}.
// IDs and names follow the error table at https://api.ynab.com/#errors.
type apiError struct {
	detail string
	id     string
	name   string
	status int
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s %s: %s", e.id, e.name, e.detail)
}

func badRequest(format string, args ...any) *apiError {
	return &apiError{status: http.StatusBadRequest, id: "400", name: "bad_request", detail: fmt.Sprintf(format, args...)}
}

func notAuthorized() *apiError {
	return &apiError{status: http.StatusUnauthorized, id: "401", name: "not_authorized", detail: "Unauthorized"}
}

func uriNotFound(method, path string) *apiError {
	return &apiError{status: http.StatusNotFound, id: "404.1", name: "not_found", detail: fmt.Sprintf("No route for %s %s", method, path)}
}

func resourceNotFound(format string, args ...any) *apiError {
	return &apiError{status: http.StatusNotFound, id: "404.2", name: "resource_not_found", detail: fmt.Sprintf(format, args...)}
}

func conflict(format string, args ...any) *apiError {
	return &apiError{status: http.StatusConflict, id: "409", name: "conflict", detail: fmt.Sprintf(format, args...)}
}

func tooManyRequests() *apiError {
	return &apiError{status: http.StatusTooManyRequests, id: "429", name: "too_many_requests", detail: "Too many requests"}
}
