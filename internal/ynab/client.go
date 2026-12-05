// Package ynab is a hand-written client for the YNAB API v1 covering the
// endpoints the CLI uses. Every call takes a context and returns typed
// records; API errors surface as *Error.
package ynab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// DefaultBaseURL is the production API root.
const DefaultBaseURL = "https://api.ynab.com/v1"

// RequestTimeout is how long one request may take, from connecting to the
// last byte of the answer, unless HTTPClient says otherwise.
const RequestTimeout = 30 * time.Second

// maxErrorBody bounds how much of an unexpected response is read for the
// error message.
const maxErrorBody = 4096

// Client calls the YNAB API with one personal access token.
type Client struct {
	// BaseURL is the API root without a trailing slash. Empty means
	// DefaultBaseURL.
	BaseURL string
	// HTTPClient performs the requests. Nil means a client with a 30-second
	// timeout.
	HTTPClient *http.Client
	// Token is the personal access token sent as a bearer token.
	Token string
	// UserAgent identifies the CLI, such as "ynab-cli/v0.1.0".
	UserAgent string
}

// get performs a GET request and decodes the "data" envelope into out.
func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, nil, out)
}

// getQuery performs a GET request with a query string and decodes the
// "data" envelope into out.
func (c *Client) getQuery(ctx context.Context, path string, query url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, query, nil, out)
}

// do performs one request and decodes the "data" envelope into out. A
// non-nil body is sent as JSON. Any 2xx status is a success; the API
// answers some creates with 200 and others with 201.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	if err := checkPlanPath(path); err != nil {
		return err
	}
	resource := resourceOf(path)
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request %s: %w", path, err)
		}
		payload = encoded
	}
	response, err := c.send(ctx, method, path, payload)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		err := decodeError(response)
		var apiErr *Error
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			apiErr.Resource = resource
		}
		return err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		err = fmt.Errorf("decode response from %s: %w", path, err)
		if method != http.MethodGet {
			// The API accepted the write, but what it stored is unknown.
			return &OutcomeUnknownError{Method: method, Path: path, Err: err}
		}
		return err
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("decode response from %s: %w", path, err)
	}
	return nil
}

// RawResponse is the status and body of a request made with Raw, exactly
// as the API returned them.
type RawResponse struct {
	Body   []byte
	Status int
}

// Raw performs one request with the path and JSON body as given and
// returns the status and body without decoding them, so a non-2xx status
// is a response, not an error. A nil body sends no body.
func (c *Client) Raw(ctx context.Context, method, path string, body []byte) (RawResponse, error) {
	response, err := c.send(ctx, method, path, body)
	if err != nil {
		return RawResponse{}, err
	}
	defer func() { _ = response.Body.Close() }()

	read, err := io.ReadAll(response.Body)
	if err != nil {
		return RawResponse{}, fmt.Errorf("read response from %s: %w", path, err)
	}
	return RawResponse{Body: read, Status: response.StatusCode}, nil
}

// planPath is the path of a plan's resource: "/plans/", the plan ID, then
// each segment, every one escaped so an ID can neither add a segment, a
// query, or a dot segment, nor be read as anything but one segment. An
// empty segment stays empty, which do refuses.
func planPath(planID string, segments ...string) string {
	var path strings.Builder
	path.WriteString("/plans")
	for _, segment := range append([]string{planID}, segments...) {
		path.WriteByte('/')
		switch segment {
		case ".", "..":
			path.WriteString(strings.ReplaceAll(segment, ".", "%2E"))
		default:
			path.WriteString(url.PathEscape(segment))
		}
	}
	return path.String()
}

// CheckID refuses text that cannot be an ID in a request path: an empty
// one, a dot segment, or one holding a character that a server could read
// as a separator or decode into one, even escaped. The IDs the API gives,
// UUIDs and a scheduled instance's UUID with a date suffix, pass.
func CheckID(id string) error {
	bad := func(r rune) bool {
		return strings.ContainsRune(`/\?#%`, r) || unicode.IsSpace(r) || unicode.IsControl(r)
	}
	switch {
	case id == "":
		return errors.New("an ID is empty; give each ID in full")
	case id == "." || id == ".." || strings.ContainsFunc(id, bad):
		return fmt.Errorf("%q is not an ID; an ID is never . or .. and has no /, \\, ?, #, %%, spaces, or control characters", id)
	}
	return nil
}

// checkPlanPath refuses a plan's resource path whose segments are not all
// IDs, before any request, as a backstop for the commands' own checks.
func checkPlanPath(path string) error {
	rest, ok := strings.CutPrefix(path, "/plans/")
	if !ok {
		return nil
	}
	for _, segment := range strings.Split(rest, "/") {
		id, err := url.PathUnescape(segment)
		if err != nil {
			id = segment
		}
		if err := CheckID(id); err != nil {
			return fmt.Errorf("request %s: %w", path, err)
		}
	}
	return nil
}

// resourceOf names what a plan's resource path asks for, such as
// "transaction X" or "category C in month M", for a not-found error; the
// API's own detail is often only "Resource not found". A path that ends
// in a collection names the record that holds it.
func resourceOf(path string) string {
	rest, ok := strings.CutPrefix(path, "/plans/")
	if !ok {
		return ""
	}
	segments := strings.Split(rest, "/")
	for i, segment := range segments {
		if unescaped, err := url.PathUnescape(segment); err == nil {
			segments[i] = unescaped
		}
	}
	// segments are the plan ID, then collection and ID pairs.
	pairs := [][2]string{{"plans", segments[0]}}
	for i := 1; i+1 < len(segments); i += 2 {
		pairs = append(pairs, [2]string{segments[i], segments[i+1]})
	}
	if len(pairs) > 1 {
		pairs = pairs[1:]
	}
	var names []string
	for i := len(pairs) - 1; i >= 0; i-- {
		names = append(names, singular(pairs[i][0])+" "+pairs[i][1])
	}
	return strings.Join(names, " in ")
}

// singular is a collection's record kind, such as "scheduled transaction"
// for scheduled_transactions.
func singular(collection string) string {
	kind := strings.ReplaceAll(collection, "_", " ")
	if stem, ok := strings.CutSuffix(kind, "ies"); ok {
		return stem + "y"
	}
	return strings.TrimSuffix(kind, "s")
}

// URL returns the absolute URL a path relative to the API root resolves to.
func (c *Client) URL(path string) string {
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	return base + path
}

// send performs one request with the token and the CLI's headers. A
// non-nil payload is sent as JSON.
func (c *Client) send(ctx context.Context, method, path string, payload []byte) (*http.Response, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.URL(path), reader)
	if err != nil {
		return nil, fmt.Errorf("build request %s: %w", path, err)
	}
	request.Header.Set("Authorization", "Bearer "+c.Token)
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.UserAgent != "" {
		request.Header.Set("User-Agent", c.UserAgent)
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: RequestTimeout}
	}
	response, err := httpClient.Do(request)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Timeout() {
			err = fmt.Errorf("request %s timed out: %w", path, err)
			if httpClient.Timeout > 0 {
				err = fmt.Errorf("request %s timed out after %s: %w", path, httpClient.Timeout, urlErr)
			}
		} else {
			err = fmt.Errorf("request %s: %w", path, err)
		}
		if method != http.MethodGet && !neverSent(err) {
			return nil, &OutcomeUnknownError{Method: method, Path: path, Err: err}
		}
		return nil, err
	}
	return response, nil
}

// neverSent reports whether a request failed before it could reach the
// API: the connection was never made.
func neverSent(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// OutcomeUnknownError is a write that may have reached the API without its
// answer arriving: the request timed out, the connection broke, or the
// response could not be read. The change may or may not have been
// applied.
type OutcomeUnknownError struct {
	Method string
	Path   string
	Err    error
}

func (e *OutcomeUnknownError) Error() string {
	return fmt.Sprintf("%v; the outcome of %s %s is unknown, so the change may or may not have been applied: read the records it would change before retrying", e.Err, e.Method, e.Path)
}

func (e *OutcomeUnknownError) Unwrap() error { return e.Err }

// decodeError maps a non-2xx response to *Error. A body that is not the
// documented error envelope still yields an *Error carrying the status.
func decodeError(response *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, maxErrorBody))
	var envelope struct {
		Error Error `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error.ID != "" {
		apiError := envelope.Error
		apiError.Status = response.StatusCode
		return &apiError
	}
	return &Error{
		Status: response.StatusCode,
		ID:     fmt.Sprint(response.StatusCode),
		Name:   http.StatusText(response.StatusCode),
		Detail: string(body),
	}
}
