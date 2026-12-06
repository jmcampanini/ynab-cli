package fakeynab_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
)

var testNow = time.Date(2026, time.September, 15, 12, 0, 0, 0, time.UTC)

type fake struct {
	plan string
	url  string
}

func start(t *testing.T, opts fakeynab.Options) *fake {
	t.Helper()
	if opts.Now.IsZero() {
		opts.Now = testNow
	}
	server := httptest.NewServer(fakeynab.New(opts))
	t.Cleanup(server.Close)
	f := &fake{url: server.URL}
	var plans struct {
		Plans []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"plans"`
	}
	f.ok(t, http.MethodGet, "/v1/plans", "", &plans)
	if len(plans.Plans) != 2 || plans.Plans[0].Name != "Household" || plans.Plans[1].Name != "Side Business" {
		t.Fatalf("plans = %+v, want Household and Side Business", plans.Plans)
	}
	f.plan = "/v1/plans/" + plans.Plans[0].ID
	return f
}

func (f *fake) send(t *testing.T, method, path, body string, header http.Header) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, f.url+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header = header
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, raw
}

func (f *fake) call(t *testing.T, method, path, body string) (int, []byte) {
	t.Helper()
	return f.send(t, method, path, body, http.Header{"Authorization": {"Bearer test-token"}})
}

// ok performs a request that must succeed and decodes its data envelope.
func (f *fake) ok(t *testing.T, method, path, body string, out any) {
	t.Helper()
	status, raw := f.call(t, method, path, body)
	if status < 200 || status > 299 {
		t.Fatalf("%s %s = %d %s", method, path, status, raw)
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	if out != nil {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

type apiError struct {
	Detail string `json:"detail"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

// fails performs a request that must fail with the API's error envelope.
func (f *fake) fails(t *testing.T, method, path, body string, status int, id, name string) {
	t.Helper()
	got, raw := f.call(t, method, path, body)
	checkError(t, method+" "+path, got, raw, status, id, name)
}

func checkError(t *testing.T, what string, got int, raw []byte, status int, id, name string) {
	t.Helper()
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil || len(envelope) != 1 || envelope["error"] == nil {
		t.Fatalf("%s: body %s is not the error envelope", what, raw)
	}
	var e apiError
	if err := json.Unmarshal(envelope["error"], &e); err != nil {
		t.Fatal(err)
	}
	if got != status || e.ID != id || e.Name != name || e.Detail == "" {
		t.Errorf("%s = %d %+v, want %d %s %s with a detail", what, got, e, status, id, name)
	}
}

type account struct {
	Balance          int64  `json:"balance"`
	ClearedBalance   int64  `json:"cleared_balance"`
	Closed           bool   `json:"closed"`
	ID               string `json:"id"`
	Name             string `json:"name"`
	OnBudget         bool   `json:"on_budget"`
	TransferPayeeID  string `json:"transfer_payee_id"`
	Type             string `json:"type"`
	UnclearedBalance int64  `json:"uncleared_balance"`
}

type category struct {
	Activity    int64   `json:"activity"`
	Available   int64   `json:"balance"`
	Budgeted    int64   `json:"budgeted"`
	Hidden      bool    `json:"hidden"`
	ID          string  `json:"id"`
	Internal    bool    `json:"internal"`
	Name        string  `json:"name"`
	GoalTarget  int64   `json:"goal_target"`
	GoalType    *string `json:"goal_type"`
	Underfunded *int64  `json:"goal_under_funded"`
}

type month struct {
	Activity      int64      `json:"activity"`
	Budgeted      int64      `json:"budgeted"`
	Categories    []category `json:"categories"`
	Income        int64      `json:"income"`
	Month         string     `json:"month"`
	ReadyToAssign int64      `json:"to_be_budgeted"`
}

type transaction struct {
	AccountID             string           `json:"account_id"`
	Amount                int64            `json:"amount"`
	Approved              bool             `json:"approved"`
	CategoryID            *string          `json:"category_id"`
	CategoryName          *string          `json:"category_name"`
	Cleared               string           `json:"cleared"`
	Date                  string           `json:"date"`
	Deleted               bool             `json:"deleted"`
	FlagColor             *string          `json:"flag_color"`
	ID                    string           `json:"id"`
	Memo                  *string          `json:"memo"`
	PayeeID               *string          `json:"payee_id"`
	PayeeName             *string          `json:"payee_name"`
	Subtransactions       []subtransaction `json:"subtransactions"`
	TransferAccountID     *string          `json:"transfer_account_id"`
	TransferTransactionID *string          `json:"transfer_transaction_id"`
}

type subtransaction struct {
	Amount     int64   `json:"amount"`
	CategoryID *string `json:"category_id"`
}

// snapshot is the slice of derived state the consistency tests compare.
type snapshot struct {
	accounts      map[string]account
	assignedLater int64
	byName        map[string]category
	month         month
}

func (f *fake) snapshot(t *testing.T) snapshot {
	t.Helper()
	var accounts struct {
		Accounts []account `json:"accounts"`
	}
	f.ok(t, http.MethodGet, f.plan+"/accounts", "", &accounts)
	var detail struct {
		Month month `json:"month"`
	}
	f.ok(t, http.MethodGet, f.plan+"/months/current", "", &detail)
	s := snapshot{accounts: map[string]account{}, byName: map[string]category{}, month: detail.Month}
	var months struct {
		Months []month `json:"months"`
	}
	f.ok(t, http.MethodGet, f.plan+"/months", "", &months)
	for _, m := range months.Months {
		if m.Month > detail.Month.Month {
			s.assignedLater += m.Budgeted
		}
	}
	for _, a := range accounts.Accounts {
		s.accounts[a.Name] = a
	}
	for _, c := range detail.Month.Categories {
		s.byName[c.Name] = c
	}
	return s
}

// checkIdentity asserts the budget identity the fake promises in the
// current month: plan account balances equal ready to assign plus every
// category's available plus what is already assigned in later months,
// which ready to assign has given up.
func checkIdentity(t *testing.T, s snapshot) {
	t.Helper()
	var balances, available int64
	for _, a := range s.accounts {
		if a.OnBudget {
			balances += a.Balance
		}
	}
	for _, c := range s.month.Categories {
		available += c.Available
	}
	if balances != s.month.ReadyToAssign+available+s.assignedLater {
		t.Errorf("plan balances %d != ready to assign %d + available %d + assigned later %d", balances, s.month.ReadyToAssign, available, s.assignedLater)
	}
}

func TestRequestsWithoutABearerTokenGetThe401Envelope(t *testing.T) {
	f := start(t, fakeynab.Options{})
	for _, header := range []http.Header{{}, {"Authorization": {"Bearer "}}, {"Authorization": {"Basic dXNlcg=="}}} {
		status, raw := f.send(t, http.MethodGet, "/v1/plans", "", header)
		checkError(t, "GET /v1/plans with "+header.Get("Authorization"), status, raw, http.StatusUnauthorized, "401", "not_authorized")
	}
	for _, value := range []string{"Bearer anything-at-all", "bearer lower-case-scheme", "BEARER upper-case-scheme"} {
		status, _ := f.send(t, http.MethodGet, "/v1/user", "", http.Header{"Authorization": {value}})
		if status != http.StatusOK {
			t.Errorf("Authorization %q = %d, want 200", value, status)
		}
	}
}

func TestFailuresUseTheAPIErrorEnvelope(t *testing.T) {
	f := start(t, fakeynab.Options{})
	s := f.snapshot(t)
	checking := s.accounts["Checking"].ID

	f.fails(t, http.MethodGet, "/v1/plans/00000000-0000-4000-8000-000000000000/accounts", "", 404, "404.2", "resource_not_found")
	f.fails(t, http.MethodGet, f.plan+"/transactions/nope", "", 404, "404.2", "resource_not_found")
	f.fails(t, http.MethodGet, f.plan+"/months/2001-01-01", "", 404, "404.2", "resource_not_found")
	f.fails(t, http.MethodGet, "/v1/budgets", "", 404, "404.1", "not_found")
	f.fails(t, http.MethodPost, f.plan+"/transactions", "{", 400, "400", "bad_request")
	f.fails(t, http.MethodPost, f.plan+"/transactions", `{"transaction":{"account_id":"`+checking+`","date":"2026-09-16","amount":-1000}}`, 400, "400", "bad_request")
	f.fails(t, http.MethodGet, f.plan+"/transactions?type=pending", "", 400, "400", "bad_request")

	create := `{"transaction":{"account_id":"` + checking + `","date":"2026-09-15","amount":-1000,"import_id":"YNAB:-1000:2026-09-15:1"}}`
	f.ok(t, http.MethodPost, f.plan+"/transactions", create, nil)
	f.fails(t, http.MethodPost, f.plan+"/transactions", create, 409, "409", "conflict")

	limited := start(t, fakeynab.Options{RateLimit: 2})
	limited.ok(t, http.MethodGet, "/v1/user", "", nil)
	limited.fails(t, http.MethodGet, "/v1/user", "", 429, "429", "too_many_requests")
}

func TestTransactionWritesMoveEveryDerivedTotal(t *testing.T) {
	f := start(t, fakeynab.Options{})
	before := f.snapshot(t)
	checkIdentity(t, before)
	checking, groceries := before.accounts["Checking"], before.byName["Groceries"]

	var created struct {
		Transaction transaction `json:"transaction"`
	}
	f.ok(t, http.MethodPost, f.plan+"/transactions", `{"transaction":{"account_id":"`+checking.ID+`","date":"2026-09-15","amount":-12340,"payee_name":"Brand New Bakery","category_id":"`+groceries.ID+`"}}`, &created)
	tx := created.Transaction
	if tx.PayeeName == nil || *tx.PayeeName != "Brand New Bakery" || tx.Approved || tx.Cleared != "uncleared" {
		t.Errorf("created = %+v, want the new payee, unapproved, uncleared", tx)
	}
	after := f.snapshot(t)
	checkIdentity(t, after)
	expectDelta(t, "checking balance", before.accounts["Checking"].Balance, after.accounts["Checking"].Balance, -12340)
	expectDelta(t, "checking uncleared", before.accounts["Checking"].UnclearedBalance, after.accounts["Checking"].UnclearedBalance, -12340)
	expectDelta(t, "groceries activity", groceries.Activity, after.byName["Groceries"].Activity, -12340)
	expectDelta(t, "groceries available", groceries.Available, after.byName["Groceries"].Available, -12340)
	expectDelta(t, "month activity", before.month.Activity, after.month.Activity, -12340)
	expectDelta(t, "ready to assign", before.month.ReadyToAssign, after.month.ReadyToAssign, 0)
	var payees struct {
		Payees []struct {
			ID string `json:"id"`
		} `json:"payees"`
	}
	f.ok(t, http.MethodGet, f.plan+"/payees", "", &payees)
	found := false
	for _, py := range payees.Payees {
		found = found || py.ID == *tx.PayeeID
	}
	if !found {
		t.Error("the payee created by name is not in the payee list")
	}

	f.ok(t, http.MethodPut, f.plan+"/transactions/"+tx.ID, `{"transaction":{"amount":-20000,"cleared":"cleared"}}`, nil)
	updated := f.snapshot(t)
	checkIdentity(t, updated)
	expectDelta(t, "checking balance after update", before.accounts["Checking"].Balance, updated.accounts["Checking"].Balance, -20000)
	expectDelta(t, "checking cleared after update", before.accounts["Checking"].ClearedBalance, updated.accounts["Checking"].ClearedBalance, -20000)
	expectDelta(t, "groceries available after update", groceries.Available, updated.byName["Groceries"].Available, -20000)

	var deleted struct {
		Transaction transaction `json:"transaction"`
	}
	f.ok(t, http.MethodDelete, f.plan+"/transactions/"+tx.ID, "", &deleted)
	if !deleted.Transaction.Deleted {
		t.Error("the delete response does not mark the transaction deleted")
	}
	restored := f.snapshot(t)
	expectDelta(t, "checking balance after delete", before.accounts["Checking"].Balance, restored.accounts["Checking"].Balance, 0)
	expectDelta(t, "groceries available after delete", groceries.Available, restored.byName["Groceries"].Available, 0)
	expectDelta(t, "month activity after delete", before.month.Activity, restored.month.Activity, 0)
	f.fails(t, http.MethodGet, f.plan+"/transactions/"+tx.ID, "", 404, "404.2", "resource_not_found")
}

func expectDelta(t *testing.T, what string, before, after, delta int64) {
	t.Helper()
	if after-before != delta {
		t.Errorf("%s moved by %d, want %d", what, after-before, delta)
	}
}

func TestIncomeRaisesReadyToAssign(t *testing.T) {
	f := start(t, fakeynab.Options{})
	before := f.snapshot(t)
	rta := before.byName["Inflow: Ready to Assign"]

	f.ok(t, http.MethodPost, f.plan+"/transactions", `{"transaction":{"account_id":"`+before.accounts["Checking"].ID+`","date":"2026-09-10","amount":250000,"payee_name":"Side gig","category_id":"`+rta.ID+`"}}`, nil)

	after := f.snapshot(t)
	checkIdentity(t, after)
	expectDelta(t, "income", before.month.Income, after.month.Income, 250000)
	expectDelta(t, "ready to assign", before.month.ReadyToAssign, after.month.ReadyToAssign, 250000)
	expectDelta(t, "month activity", before.month.Activity, after.month.Activity, 0)
}

func TestAssigningMovesAvailableReadyToAssignAndTheTarget(t *testing.T) {
	f := start(t, fakeynab.Options{})
	before := f.snapshot(t)
	groceries := before.byName["Groceries"]
	if groceries.GoalType == nil || *groceries.GoalType != "NEED" || groceries.Underfunded == nil || *groceries.Underfunded <= 0 {
		t.Fatalf("seed Groceries = %+v, want an underfunded NEED target", groceries)
	}

	var saved struct {
		Category category `json:"category"`
	}
	f.ok(t, http.MethodPatch, f.plan+"/months/current/categories/"+groceries.ID, `{"category":{"budgeted":`+itoa(groceries.GoalTarget)+`}}`, &saved)

	after := f.snapshot(t)
	checkIdentity(t, after)
	raised := groceries.GoalTarget - groceries.Budgeted
	if saved.Category.Budgeted != groceries.GoalTarget || *saved.Category.Underfunded != 0 {
		t.Errorf("saved = %+v, want assigned at the target and nothing underfunded", saved.Category)
	}
	expectDelta(t, "groceries available", groceries.Available, after.byName["Groceries"].Available, raised)
	expectDelta(t, "month assigned", before.month.Budgeted, after.month.Budgeted, raised)
	expectDelta(t, "ready to assign", before.month.ReadyToAssign, after.month.ReadyToAssign, -raised)

	var movements struct {
		MoneyMovements []struct {
			Amount int64   `json:"amount"`
			From   *string `json:"from_category_id"`
			To     *string `json:"to_category_id"`
		} `json:"money_movements"`
	}
	f.ok(t, http.MethodGet, f.plan+"/months/current/money_movements", "", &movements)
	last := movements.MoneyMovements[len(movements.MoneyMovements)-1]
	if last.Amount != raised || last.From != nil || last.To == nil || *last.To != groceries.ID {
		t.Errorf("last movement = %+v, want %d from ready to assign to Groceries", last, raised)
	}
}

func TestTransfersKeepBothSidesInStep(t *testing.T) {
	f := start(t, fakeynab.Options{})
	before := f.snapshot(t)
	checking, savings := before.accounts["Checking"], before.accounts["Savings"]

	var created struct {
		Transaction transaction `json:"transaction"`
	}
	f.ok(t, http.MethodPost, f.plan+"/transactions", `{"transaction":{"account_id":"`+checking.ID+`","date":"2026-09-14","amount":-50000,"payee_id":"`+savings.TransferPayeeID+`","category_id":"`+before.byName["Groceries"].ID+`"}}`, &created)
	tx := created.Transaction
	if tx.TransferAccountID == nil || *tx.TransferAccountID != savings.ID || tx.CategoryID != nil || tx.TransferTransactionID == nil {
		t.Fatalf("transfer = %+v, want a link to Savings and no category", tx)
	}
	var other struct {
		Transaction transaction `json:"transaction"`
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions/"+*tx.TransferTransactionID, "", &other)
	if other.Transaction.Amount != 50000 || other.Transaction.AccountID != savings.ID || *other.Transaction.TransferTransactionID != tx.ID {
		t.Errorf("other side = %+v, want +50000 in Savings linked back", other.Transaction)
	}
	after := f.snapshot(t)
	checkIdentity(t, after)
	expectDelta(t, "checking", checking.Balance, after.accounts["Checking"].Balance, -50000)
	expectDelta(t, "savings", savings.Balance, after.accounts["Savings"].Balance, 50000)
	expectDelta(t, "month activity", before.month.Activity, after.month.Activity, 0)
	expectDelta(t, "ready to assign", before.month.ReadyToAssign, after.month.ReadyToAssign, 0)

	f.ok(t, http.MethodPatch, f.plan+"/transactions", `{"transactions":[{"id":"`+tx.ID+`","amount":-75000}]}`, nil)
	f.ok(t, http.MethodGet, f.plan+"/transactions/"+*tx.TransferTransactionID, "", &other)
	if other.Transaction.Amount != 75000 {
		t.Errorf("other side after update = %d, want 75000", other.Transaction.Amount)
	}

	f.ok(t, http.MethodDelete, f.plan+"/transactions/"+*tx.TransferTransactionID, "", nil)
	f.fails(t, http.MethodGet, f.plan+"/transactions/"+tx.ID, "", 404, "404.2", "resource_not_found")
	restored := f.snapshot(t)
	expectDelta(t, "checking after delete", checking.Balance, restored.accounts["Checking"].Balance, 0)
	expectDelta(t, "savings after delete", savings.Balance, restored.accounts["Savings"].Balance, 0)
}

func TestSplitsChargeEachLineToItsCategory(t *testing.T) {
	f := start(t, fakeynab.Options{})
	before := f.snapshot(t)
	groceries, household := before.byName["Groceries"], before.byName["Household Supplies"]
	visa := before.accounts["Visa Rewards"].ID

	f.fails(t, http.MethodPost, f.plan+"/transactions", `{"transaction":{"account_id":"`+visa+`","date":"2026-09-12","amount":-100000,"subtransactions":[{"amount":-60000,"category_id":"`+groceries.ID+`"},{"amount":-30000,"category_id":"`+household.ID+`"}]}}`, 400, "400", "bad_request")
	var created struct {
		Transaction transaction `json:"transaction"`
	}
	f.ok(t, http.MethodPost, f.plan+"/transactions", `{"transaction":{"account_id":"`+visa+`","date":"2026-09-12","amount":-100000,"payee_name":"Costco","subtransactions":[{"amount":-60000,"category_id":"`+groceries.ID+`"},{"amount":-40000,"category_id":"`+household.ID+`","memo":"towels"}]}}`, &created)

	if created.Transaction.CategoryID != nil || created.Transaction.CategoryName == nil || *created.Transaction.CategoryName != "Split" || len(created.Transaction.Subtransactions) != 2 {
		t.Errorf("split = %+v, want category Split with two lines", created.Transaction)
	}
	after := f.snapshot(t)
	checkIdentity(t, after)
	expectDelta(t, "groceries activity", groceries.Activity, after.byName["Groceries"].Activity, -60000)
	expectDelta(t, "household activity", household.Activity, after.byName["Household Supplies"].Activity, -40000)
	expectDelta(t, "visa balance", before.accounts["Visa Rewards"].Balance, after.accounts["Visa Rewards"].Balance, -100000)
}

func TestBulkUpdatesApplyTogetherOrNotAtAll(t *testing.T) {
	f := start(t, fakeynab.Options{})
	var listing struct {
		Transactions []transaction `json:"transactions"`
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions?type=unapproved", "", &listing)
	unapproved := listing.Transactions
	var uncategorized []transaction
	for _, tx := range unapproved {
		if tx.CategoryID == nil && len(tx.Subtransactions) == 0 && tx.TransferAccountID == nil && tx.Amount < 0 {
			uncategorized = append(uncategorized, tx)
		}
	}
	if len(unapproved) < 2 || len(uncategorized) == 0 {
		t.Fatalf("seed has %d unapproved, %d of them uncategorized outflows; want both", len(unapproved), len(uncategorized))
	}
	before := f.snapshot(t)
	dining := before.byName["Dining Out"]

	f.fails(t, http.MethodPatch, f.plan+"/transactions", `{"transactions":[{"id":"`+unapproved[0].ID+`","approved":true},{"id":"missing","approved":true}]}`, 400, "400", "bad_request")
	f.ok(t, http.MethodGet, f.plan+"/transactions?type=unapproved", "", &listing)
	if len(listing.Transactions) != len(unapproved) {
		t.Fatalf("a rejected bulk update changed %d transactions", len(unapproved)-len(listing.Transactions))
	}

	target := uncategorized[0]
	var saved struct {
		TransactionIDs []string      `json:"transaction_ids"`
		Transactions   []transaction `json:"transactions"`
	}
	f.ok(t, http.MethodPatch, f.plan+"/transactions", `{"transactions":[{"id":"`+unapproved[0].ID+`","approved":true},{"id":"`+target.ID+`","approved":true,"category_id":"`+dining.ID+`","flag_color":"green"}]}`, &saved)
	if len(saved.TransactionIDs) != 2 || len(saved.Transactions) != 2 {
		t.Errorf("bulk response = %+v, want both records", saved)
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions?type=unapproved", "", &listing)
	expectDelta(t, "unapproved count", int64(len(unapproved)), int64(len(listing.Transactions)), -2)
	after := f.snapshot(t)
	checkIdentity(t, after)
	expectDelta(t, "dining activity", dining.Activity, after.byName["Dining Out"].Activity, target.Amount)
	expectDelta(t, "ready to assign", before.month.ReadyToAssign, after.month.ReadyToAssign, -target.Amount)
}

func TestTransactionListingsApplyTheirFilters(t *testing.T) {
	f := start(t, fakeynab.Options{})
	var all, window, month, uncategorized struct {
		Transactions []transaction `json:"transactions"`
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions", "", &all)
	f.ok(t, http.MethodGet, f.plan+"/transactions?since_date=2026-09-01&until_date=2026-09-10", "", &window)
	f.ok(t, http.MethodGet, f.plan+"/months/2026-08-01/transactions", "", &month)
	f.ok(t, http.MethodGet, f.plan+"/transactions?type=uncategorized", "", &uncategorized)

	for i := 1; i < len(all.Transactions); i++ {
		if all.Transactions[i].Date < all.Transactions[i-1].Date {
			t.Fatalf("listing is not oldest first at %d", i)
		}
	}
	if len(window.Transactions) == 0 || len(month.Transactions) == 0 || len(uncategorized.Transactions) == 0 {
		t.Fatal("a filtered listing is empty")
	}
	for _, tx := range window.Transactions {
		if tx.Date < "2026-09-01" || tx.Date > "2026-09-10" {
			t.Errorf("window listing has %s", tx.Date)
		}
	}
	for _, tx := range month.Transactions {
		if !strings.HasPrefix(tx.Date, "2026-08-") {
			t.Errorf("August listing has %s", tx.Date)
		}
	}
	for _, tx := range uncategorized.Transactions {
		if tx.CategoryID != nil || len(tx.Subtransactions) > 0 {
			t.Errorf("uncategorized listing has %+v", tx)
		}
	}
}

func TestDeltaRequestsReturnOnlyWhatChanged(t *testing.T) {
	f := start(t, fakeynab.Options{})
	before := f.snapshot(t)
	var first struct {
		ServerKnowledge int64         `json:"server_knowledge"`
		Transactions    []transaction `json:"transactions"`
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions", "", &first)

	var created struct {
		ServerKnowledge int64       `json:"server_knowledge"`
		Transaction     transaction `json:"transaction"`
	}
	f.ok(t, http.MethodPost, f.plan+"/transactions", `{"transaction":{"account_id":"`+before.accounts["Cash"].ID+`","date":"2026-09-15","amount":-5000,"category_id":"`+before.byName["Coffee"].ID+`"}}`, &created)
	if created.ServerKnowledge != first.ServerKnowledge+1 {
		t.Errorf("server knowledge after one write = %d, want %d", created.ServerKnowledge, first.ServerKnowledge+1)
	}

	known := "?last_knowledge_of_server=" + itoa(first.ServerKnowledge)
	var transactions struct {
		Transactions []transaction `json:"transactions"`
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions"+known, "", &transactions)
	if len(transactions.Transactions) != 1 || transactions.Transactions[0].ID != created.Transaction.ID {
		t.Errorf("transaction delta = %+v, want only the new transaction", transactions.Transactions)
	}
	var accounts struct {
		Accounts []account `json:"accounts"`
	}
	f.ok(t, http.MethodGet, f.plan+"/accounts"+known, "", &accounts)
	if len(accounts.Accounts) != 1 || accounts.Accounts[0].Name != "Cash" {
		t.Errorf("account delta = %+v, want only Cash", accounts.Accounts)
	}
	var categories struct {
		Groups []struct {
			Categories []category `json:"categories"`
		} `json:"category_groups"`
	}
	f.ok(t, http.MethodGet, f.plan+"/categories"+known, "", &categories)
	if len(categories.Groups) != 1 || len(categories.Groups[0].Categories) != 1 || categories.Groups[0].Categories[0].Name != "Coffee" {
		t.Errorf("category delta = %+v, want only Coffee", categories.Groups)
	}

	f.ok(t, http.MethodDelete, f.plan+"/transactions/"+created.Transaction.ID, "", nil)
	f.ok(t, http.MethodGet, f.plan+"/transactions"+known, "", &transactions)
	if len(transactions.Transactions) != 1 || !transactions.Transactions[0].Deleted {
		t.Errorf("delta after delete = %+v, want the transaction marked deleted", transactions.Transactions)
	}
}

func TestRequestLogRecordsEveryAPIRequestInOrder(t *testing.T) {
	f := start(t, fakeynab.Options{})
	f.call(t, http.MethodGet, f.plan+"/transactions?type=unapproved&since_date=2026-09-01", "")
	f.call(t, http.MethodPost, f.plan+"/payees", `{"payee": {"name": "Logged Payee"}}`)
	f.send(t, http.MethodGet, "/v1/user", "", http.Header{})
	f.call(t, http.MethodGet, "/plans", "")
	f.call(t, http.MethodPost, "/v2/plans", "not json")
	f.send(t, http.MethodGet, "/_fake/state", "", http.Header{})

	status, raw := f.send(t, http.MethodGet, "/_fake/requests", "", http.Header{})
	if status != http.StatusOK {
		t.Fatalf("requests = %d", status)
	}
	var log []struct {
		Body   json.RawMessage `json:"body"`
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Query  string          `json:"query"`
		Seq    int             `json:"seq"`
		Status int             `json:"status"`
	}
	if err := json.Unmarshal(raw, &log); err != nil {
		t.Fatal(err)
	}
	if len(log) != 6 {
		t.Fatalf("log has %d entries, want every request outside /_fake: %s", len(log), raw)
	}
	want := []struct {
		body, method, path, query string
		status                    int
	}{
		{"null", "GET", "/v1/plans", "", 200},
		{"null", "GET", f.plan + "/transactions", "type=unapproved&since_date=2026-09-01", 200},
		{`{"payee":{"name":"Logged Payee"}}`, "POST", f.plan + "/payees", "", 201},
		{"null", "GET", "/v1/user", "", 401},
		{"null", "GET", "/plans", "", 404},
		{`"not json"`, "POST", "/v2/plans", "", 404},
	}
	for i, w := range want {
		got := log[i]
		if got.Seq != i+1 || got.Method != w.method || got.Path != w.path || got.Query != w.query || got.Status != w.status || string(got.Body) != w.body {
			t.Errorf("entry %d = %+v (body %s), want %+v", i, got, got.Body, w)
		}
	}
}

func (f *fake) state(t *testing.T) []byte {
	t.Helper()
	status, raw := f.send(t, http.MethodGet, "/_fake/state", "", http.Header{})
	if status != http.StatusOK {
		t.Fatalf("state = %d", status)
	}
	return raw
}

func TestStateIsCanonicalAndResetRestoresTheSeed(t *testing.T) {
	a, b := start(t, fakeynab.Options{}), start(t, fakeynab.Options{})
	seedState := a.state(t)
	if !bytes.Equal(seedState, b.state(t)) {
		t.Fatal("two fakes with the same clock start in different states")
	}
	a.snapshot(t)
	if !bytes.Equal(seedState, a.state(t)) {
		t.Fatal("reads changed the state")
	}

	write := `{"payee":{"name":"State Check"}}`
	a.ok(t, http.MethodPost, a.plan+"/payees", write, nil)
	b.ok(t, http.MethodPost, b.plan+"/payees", write, nil)
	changed := a.state(t)
	if bytes.Equal(seedState, changed) || !bytes.Equal(changed, b.state(t)) {
		t.Fatal("the same write did not produce the same, changed state in both fakes")
	}

	status, _ := a.send(t, http.MethodPost, "/_fake/reset", "", http.Header{})
	if status != http.StatusOK {
		t.Fatalf("reset = %d", status)
	}
	if !bytes.Equal(seedState, a.state(t)) {
		t.Error("reset did not restore the seed state")
	}
	_, raw := a.send(t, http.MethodGet, "/_fake/requests", "", http.Header{})
	if strings.TrimSpace(string(raw)) != "[]" {
		t.Errorf("request log after reset = %s, want []", raw)
	}
	if status, _ := a.send(t, http.MethodGet, "/_fake/health", "", http.Header{}); status != http.StatusOK {
		t.Errorf("health = %d, want 200", status)
	}
}

func itoa(n int64) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

func TestAssigningAheadLowersReadyToAssignNow(t *testing.T) {
	f := start(t, fakeynab.Options{})
	before := f.snapshot(t)
	var months struct {
		Months []month `json:"months"`
	}
	f.ok(t, http.MethodGet, f.plan+"/months", "", &months)
	august, october := months.Months[2], months.Months[4]

	f.assign(t, "2026-10-01", before.byName["Rent"].ID, 500000)

	after := f.snapshot(t)
	checkIdentity(t, after)
	expectDelta(t, "September ready to assign", before.month.ReadyToAssign, after.month.ReadyToAssign, -500000)
	f.ok(t, http.MethodGet, f.plan+"/months", "", &months)
	expectDelta(t, "October ready to assign", october.ReadyToAssign, months.Months[4].ReadyToAssign, -500000)
	expectDelta(t, "August ready to assign", august.ReadyToAssign, months.Months[2].ReadyToAssign, 0)
}

func TestPayeeCategorizationFollowsTheSpecRules(t *testing.T) {
	f := start(t, fakeynab.Options{})
	s := f.snapshot(t)
	var payees struct {
		Payees []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"payees"`
	}
	f.ok(t, http.MethodGet, f.plan+"/payees", "", &payees)
	ids := map[string]string{}
	for _, py := range payees.Payees {
		ids[py.Name] = py.ID
	}
	costco := f.plan + "/payees/" + ids["Costco"]
	groceries := s.byName["Groceries"].ID

	for _, body := range []string{
		`{"payee":{"categorization":"fixed"}}`,
		`{"payee":{"categorization":"sometimes"}}`,
		`{"payee":{"categorization":null}}`,
		`{"payee":{"default_category_id":"` + groceries + `"}}`,
		`{"payee":{"categorization":"fixed","default_category_id":"` + s.byName["Old Hobby"].ID + `"}}`,
		`{"payee":{"categorization":"fixed","default_category_id":"` + s.byName["Visa Rewards"].ID + `"}}`,
	} {
		f.fails(t, http.MethodPatch, costco, body, 400, "400", "bad_request")
	}

	type payee struct {
		Categorization    string  `json:"categorization"`
		DefaultCategoryID *string `json:"default_category_id"`
	}
	var saved struct {
		Payee payee `json:"payee"`
	}
	f.ok(t, http.MethodPatch, costco, `{"payee":{"categorization":"fixed","default_category_id":"`+groceries+`"}}`, &saved)
	var read struct {
		Payee payee `json:"payee"`
	}
	f.ok(t, http.MethodGet, costco, "", &read)
	if read.Payee.Categorization != "fixed" || read.Payee.DefaultCategoryID == nil || *read.Payee.DefaultCategoryID != groceries {
		t.Errorf("payee after fixing = %+v, want fixed to Groceries", read.Payee)
	}
	f.ok(t, http.MethodPatch, costco, `{"payee":{"categorization":"none"}}`, &saved)
	if saved.Payee.Categorization != "none" || saved.Payee.DefaultCategoryID != nil {
		t.Errorf("payee after none = %+v, want no default category", saved.Payee)
	}

	f.ok(t, http.MethodPatch, f.plan+"/payees/"+ids["Starting Balance"], `{"payee":{"name":"Starting Balance","hidden":true}}`, nil)
	f.fails(t, http.MethodPatch, costco, `{"payee":{"name":"Starting Balance 2"}}`, 400, "400", "bad_request")
}

func TestRenamingDoesNotMarkTransactionsChanged(t *testing.T) {
	f := start(t, fakeynab.Options{})
	groceries := f.snapshot(t).byName["Groceries"].ID
	var first struct {
		ServerKnowledge int64 `json:"server_knowledge"`
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions", "", &first)

	f.ok(t, http.MethodPatch, f.plan+"/categories/"+groceries, `{"category":{"name":"Food at Home"}}`, nil)

	known := "?last_knowledge_of_server=" + itoa(first.ServerKnowledge)
	var transactions struct {
		Transactions []transaction `json:"transactions"`
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions"+known, "", &transactions)
	var scheduled struct {
		Scheduled []struct{} `json:"scheduled_transactions"`
	}
	f.ok(t, http.MethodGet, f.plan+"/scheduled_transactions"+known, "", &scheduled)
	var categories struct {
		Groups []struct {
			Categories []category `json:"categories"`
		} `json:"category_groups"`
	}
	f.ok(t, http.MethodGet, f.plan+"/categories"+known, "", &categories)
	if len(transactions.Transactions) != 0 || len(scheduled.Scheduled) != 0 {
		t.Errorf("rename delta has %d transactions and %d scheduled, want none", len(transactions.Transactions), len(scheduled.Scheduled))
	}
	if len(categories.Groups) != 1 || len(categories.Groups[0].Categories) != 1 || categories.Groups[0].Categories[0].Name != "Food at Home" {
		t.Errorf("rename delta categories = %+v, want only the renamed one", categories.Groups)
	}
}

func TestTypeErrorsNameTheField(t *testing.T) {
	f := start(t, fakeynab.Options{})
	checking := f.snapshot(t).accounts["Checking"].ID
	cases := map[string]string{
		`{"transaction":{"account_id":"` + checking + `","date":"2026-09-15","amount":"12"}}`:                                                      "transaction.amount",
		`{"transaction":{"account_id":"` + checking + `","date":"2026-09-15","amount":-1000,"subtransactions":[{"amount":-500},{"amount":true}]}}`: "transaction.subtransactions[1].amount",
		`{"transactions":[{"account_id":7}]}`: "transactions[0].account_id",
	}
	for body, field := range cases {
		status, raw := f.call(t, http.MethodPost, f.plan+"/transactions", body)
		checkError(t, "POST "+body, status, raw, 400, "400", "bad_request")
		if !strings.Contains(string(raw), field) {
			t.Errorf("POST %s detail %s does not name %s", body, raw, field)
		}
	}
}
