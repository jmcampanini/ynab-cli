package fakeynab

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Options configure a fake.
type Options struct {
	// Now is the fake's clock: every "now" value it reports and every
	// date it seeds derives from it. The zero value means the real clock
	// at the time New is called.
	Now time.Time
	// RateLimit is how many /v1 requests one token may make since start
	// or the last reset before the fake answers 429. Zero disables it.
	RateLimit int
}

// Server is a stateful fake of the YNAB API. It serves the API under
// /v1 and the control endpoints under /_fake; every request outside
// /_fake is logged, including those it answers 404. It is safe for concurrent
// use; requests are handled one at a time.
type Server struct {
	knowledge int64
	log       []loggedRequest
	mu        sync.Mutex
	now       time.Time
	rateLimit int
	routes    []route
	st        *store
	tokenUse  map[string]int
	versions  map[string]version
}

type loggedRequest struct {
	Seq    int             `json:"seq"`
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Query  string          `json:"query"`
	Body   json.RawMessage `json:"body"`
	Status int             `json:"status"`
}

// version is the server knowledge at which an entity last changed, and
// the rendering it changed to.
type version struct {
	knowledge int64
	rendered  string
}

const seedKnowledge = 1000

// New returns a fake holding the seed data laid out around opts.Now.
func New(opts Options) *Server {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	s := &Server{now: now.UTC().Truncate(time.Second), rateLimit: opts.RateLimit}
	s.routes = apiRoutes()
	s.reset()
	return s
}

// Reset restores the seed state and clears the request log.
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reset()
}

func (s *Server) reset() {
	s.st = seed(s.now)
	s.log = nil
	s.tokenUse = map[string]int{}
	s.knowledge = seedKnowledge
	s.versions = map[string]version{}
	s.refreshVersions()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/_fake/") {
		s.serveControl(w, r)
		return
	}
	s.serveAPI(w, r)
}

func (s *Server) serveControl(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.URL.Path == "/_fake/health" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case r.URL.Path == "/_fake/requests" && r.Method == http.MethodGet:
		log := s.log
		if log == nil {
			log = []loggedRequest{}
		}
		writeJSON(w, http.StatusOK, log)
	case r.URL.Path == "/_fake/state" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		encoder := json.NewEncoder(w)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(s.state())
	case r.URL.Path == "/_fake/reset" && r.Method == http.MethodPost:
		s.reset()
		writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
	default:
		http.Error(w, "unknown control endpoint", http.StatusNotFound)
	}
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	s.mu.Lock()
	defer s.mu.Unlock()

	status, payload := s.handle(r, body)
	s.log = append(s.log, loggedRequest{
		Seq: len(s.log) + 1, Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
		Body: loggedBody(body), Status: status,
	})
	writeJSON(w, status, payload)
}

// loggedBody is the request body as the log keeps it: null when empty,
// the JSON value when it parses, and otherwise the raw text as a JSON
// string.
func loggedBody(body []byte) json.RawMessage {
	if len(bytes.TrimSpace(body)) == 0 {
		return json.RawMessage("null")
	}
	var compact bytes.Buffer
	if json.Compact(&compact, body) == nil {
		return compact.Bytes()
	}
	text, _ := json.Marshal(string(body))
	return text
}

// handle answers one request outside /_fake with a status and a JSON
// payload, either the data envelope or the error envelope.
func (s *Server) handle(r *http.Request, body []byte) (int, any) {
	if r.URL.Path != "/v1" && !strings.HasPrefix(r.URL.Path, "/v1/") {
		return errorPayload(uriNotFound(r.Method, r.URL.Path))
	}
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return errorPayload(notAuthorized())
	}
	if s.rateLimit > 0 {
		s.tokenUse[token]++
		if s.tokenUse[token] > s.rateLimit {
			return errorPayload(tooManyRequests())
		}
	}

	segments := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1"), "/"), "/")
	rt, params := s.match(r.Method, segments)
	if rt == nil {
		return errorPayload(uriNotFound(r.Method, r.URL.Path))
	}
	c := &call{body: body, params: params, query: r.URL.Query(), s: s}
	if ref, ok := params["plan_id"]; ok {
		c.plan = s.st.planByRef(ref)
		if c.plan == nil {
			return errorPayload(resourceNotFound("Plan %s not found", ref))
		}
	}

	var snapshot *store
	if rt.write {
		snapshot = s.st.clone()
	}
	res, apiErr := rt.handle(c)
	if apiErr != nil {
		if snapshot != nil {
			s.st = snapshot
		}
		return errorPayload(apiErr)
	}
	if rt.write {
		s.knowledge++
		c.plan.lastModified = s.st.now
		s.refreshVersions()
	}
	return res.status, map[string]any{"data": res.data()}
}

type errorDetail struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Detail string `json:"detail"`
}

func errorPayload(err *apiError) (int, any) {
	return err.status, map[string]errorDetail{"error": {ID: err.id, Name: err.name, Detail: err.detail}}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
}

// call is one routed API request.
type call struct {
	body   []byte
	params map[string]string
	plan   *plan
	query  url.Values
	s      *Server
	v      *view
}

func (c *call) view() *view {
	if c.v == nil {
		c.v = newView(c.plan, c.s.st.now)
	}
	return c.v
}

// fresh discards the cached view after a write so the response shows
// the new derived values.
func (c *call) fresh() *view {
	c.v = nil
	return c.view()
}

// knowledge is the server knowledge a response reports: after a write
// it already counts that write.
func (c *call) knowledge() int64 {
	return c.s.knowledge
}

// changedSince parses last_knowledge_of_server. It returns nil for a
// full read, or a predicate reporting which entity keys changed after
// the given knowledge.
func (c *call) changedSince() (func(string) bool, *apiError) {
	text := c.query.Get("last_knowledge_of_server")
	if text == "" {
		return nil, nil
	}
	known, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return nil, badRequest("last_knowledge_of_server must be an integer")
	}
	return func(key string) bool { return c.s.versions[key].knowledge > known }, nil
}

type response struct {
	data   func() any
	status int
}

func ok(data func() any) response {
	return response{status: http.StatusOK, data: data}
}

func created(data func() any) response {
	return response{status: http.StatusCreated, data: data}
}

type route struct {
	handle  func(*call) (response, *apiError)
	method  string
	pattern []string
	write   bool
}

func (s *Server) match(method string, segments []string) (*route, map[string]string) {
	for i := range s.routes {
		rt := &s.routes[i]
		if rt.method != method || len(rt.pattern) != len(segments) {
			continue
		}
		params := map[string]string{}
		matched := true
		for j, part := range rt.pattern {
			if name, isParam := strings.CutPrefix(part, "{"); isParam {
				params[strings.TrimSuffix(name, "}")] = segments[j]
			} else if part != segments[j] {
				matched = false
				break
			}
		}
		if matched {
			return rt, params
		}
	}
	return nil, nil
}

func get(pattern string, handle func(*call) (response, *apiError)) route {
	return route{method: http.MethodGet, pattern: strings.Split(pattern, "/"), handle: handle}
}

func write(method, pattern string, handle func(*call) (response, *apiError)) route {
	return route{method: method, pattern: strings.Split(pattern, "/"), handle: handle, write: true}
}

// apiRoutes lists every endpoint the fake serves. A literal segment is
// listed before a parameter in the same position so it wins.
func apiRoutes() []route {
	return []route{
		get("user", getUser),
		get("plans", getPlans),
		get("plans/{plan_id}", getPlan),
		get("plans/{plan_id}/settings", getPlanSettings),
		get("plans/{plan_id}/accounts", getAccounts),
		write(http.MethodPost, "plans/{plan_id}/accounts", createAccount),
		get("plans/{plan_id}/accounts/{account_id}", getAccount),
		get("plans/{plan_id}/accounts/{account_id}/transactions", getAccountTransactions),
		get("plans/{plan_id}/categories", getCategories),
		write(http.MethodPost, "plans/{plan_id}/categories", createCategory),
		get("plans/{plan_id}/categories/{category_id}", getCategory),
		write(http.MethodPatch, "plans/{plan_id}/categories/{category_id}", updateCategory),
		get("plans/{plan_id}/categories/{category_id}/transactions", getCategoryTransactions),
		write(http.MethodPost, "plans/{plan_id}/category_groups", createCategoryGroup),
		write(http.MethodPatch, "plans/{plan_id}/category_groups/{category_group_id}", updateCategoryGroup),
		get("plans/{plan_id}/payees", getPayees),
		write(http.MethodPost, "plans/{plan_id}/payees", createPayee),
		get("plans/{plan_id}/payees/{payee_id}", getPayee),
		write(http.MethodPatch, "plans/{plan_id}/payees/{payee_id}", updatePayee),
		get("plans/{plan_id}/payees/{payee_id}/transactions", getPayeeTransactions),
		get("plans/{plan_id}/payee_locations", getPayeeLocations),
		get("plans/{plan_id}/months", getMonths),
		get("plans/{plan_id}/months/{month}", getMonth),
		get("plans/{plan_id}/months/{month}/categories/{category_id}", getMonthCategory),
		write(http.MethodPatch, "plans/{plan_id}/months/{month}/categories/{category_id}", updateMonthCategory),
		get("plans/{plan_id}/months/{month}/transactions", getMonthTransactions),
		get("plans/{plan_id}/months/{month}/money_movements", getMonthMoneyMovements),
		get("plans/{plan_id}/months/{month}/money_movement_groups", getMonthMoneyMovementGroups),
		get("plans/{plan_id}/money_movements", getMoneyMovements),
		get("plans/{plan_id}/money_movement_groups", getMoneyMovementGroups),
		get("plans/{plan_id}/transactions", getTransactions),
		write(http.MethodPost, "plans/{plan_id}/transactions", createTransactions),
		write(http.MethodPatch, "plans/{plan_id}/transactions", updateTransactions),
		{method: http.MethodPost, pattern: []string{"plans", "{plan_id}", "transactions", "import"}, handle: importTransactions},
		get("plans/{plan_id}/transactions/{transaction_id}", getTransaction),
		write(http.MethodPut, "plans/{plan_id}/transactions/{transaction_id}", replaceTransaction),
		write(http.MethodDelete, "plans/{plan_id}/transactions/{transaction_id}", deleteTransaction),
		get("plans/{plan_id}/scheduled_transactions", getScheduledTransactions),
		get("plans/{plan_id}/scheduled_transactions/{scheduled_transaction_id}", getScheduledTransaction),
	}
}
