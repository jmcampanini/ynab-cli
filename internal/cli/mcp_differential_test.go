package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
	"github.com/jmcampanini/ynab-cli/internal/status"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The differential suite runs each case twice, once as a tool call through
// a real MCP client over HTTP and once as the command line, each against a
// fake YNAB API of its own reset to the same seed. It compares what an
// agent and a script would see and what each left behind: the records,
// summary, details, counts, notices, the error's category and message,
// every /v1 request in order with its method, path, query, and body, and
// the fake's end state byte for byte.
//
// Four differences are allowed, and each is stated here and in the help
// of ynab mcp:
//   - The command line resolves the plan with GET /v1/plans before its
//     requests; the server resolved it once at start. So the command's
//     log must be the call's log after one leading GET /v1/plans, except
//     for plans_list and plans_get, whose records come from that endpoint
//     and are read fresh on every call.
//   - A listing tool returns brief records unless the call sets full. The
//     fields brief leaves out are pinned in diffBrief, apart from the
//     registry, and a brief call's records must equal the command's with
//     exactly those removed and the rest in the same order. A call with
//     full must return the command's records as printed.
//   - An error message names arguments instead of flags, and a tool call
//     instead of a ynab command line. Each error case pins the whole text
//     the agent receives as a literal.
//   - The server's input schema refuses some arguments before any command
//     runs, with its own message: a value of the wrong type, out of range,
//     or not among the choices. For each such case the command must refuse
//     the same input, send no write, and leave the fake as seeded, and its
//     message is pinned too. A case with no command line says why, such as
//     offset, which only the server takes.
//
// A collection tool's limit defaults to 40 where the command's defaults to
// 1000, so a case that leaves limit out gives the command --limit 40.

// diffCase is one tool call and the command line that makes the same
// request.
type diffCase struct {
	tool string
	args string
	// cli is the command's words and flags. The suite adds the machine
	// format a script would use, and --allow-writes to a write that is not
	// a dry run. nil marks a call with no command line, and noCLI says why.
	cli []string
	// skip is how many of the command's records the call's offset skips.
	skip int
	// wantError is the call's whole error text when it must fail.
	wantError string
	// cliError marks a call the server's input schema refuses, the fourth
	// difference: it is the command's own error text for the same input.
	cliError string
	// noCLI says why a call the server refuses has no command line.
	noCLI string
	// wantDetails pins the details the call returns, as JSON.
	wantDetails string
}

// diffBrief is the record fields each listing tool leaves out unless the
// call sets full, written out here so the suite does not take them from
// the registry it checks.
var diffBrief = map[string][]string{
	"accounts_list": {"transfer_payee_id"},
	"categories_list": {
		"group_id", "target.cadence", "target.cadence_frequency", "target.day", "target.needs_whole_amount",
		"target.created_month", "target.months_to_assign", "target.overall_funded", "target.overall_left",
		"target.percent_complete", "target.snoozed_at",
	},
	"payees_list":         {"transfer_account_id"},
	"scheduled_list":      {"account_id", "payee_id", "category_id", "transfer_account_id", "subtransactions.payee_id", "subtransactions.category_id", "subtransactions.transfer_account_id"},
	"transactions_list":   diffTransactionBrief,
	"transactions_review": diffTransactionBrief,
}

var diffTransactionBrief = []string{
	"account_id", "payee_id", "category_id", "transfer_account_id", "transfer_transaction_id",
	"matched_transaction_id", "import_id", "import_payee_name", "import_payee_name_original",
	"subtransactions.payee_id", "subtransactions.category_id", "subtransactions.transfer_account_id",
	"subtransactions.transfer_transaction_id",
}

// Seeded IDs the cases name.
const (
	venmoID       = "00000006-0000-4000-8000-000000000012" // Checking, cleared, uncategorized
	amazonID      = "00000006-0000-4000-8000-00000000010e" // Visa Rewards, unapproved
	wholeFoodsID  = "00000006-0000-4000-8000-00000000010f" // Visa Rewards, unapproved
	blueBottleID  = "00000006-0000-4000-8000-000000000110" // Checking, needs both
	steamID       = "00000006-0000-4000-8000-000000000112" // Checking, needs both, imported
	acmeID        = "00000006-0000-4000-8000-000000000114" // Checking, inflow, needs both
	chevronID     = "00000006-0000-4000-8000-000000000085" // Checking, reconciled
	amazonSplitID = "00000006-0000-4000-8000-00000000010a" // Visa Rewards split
	missingID     = "00000006-0000-4000-8000-ffffffffffff"
	rentDueID     = "00000008-0000-4000-8000-000000000001" // scheduled rent
	shellImportID = "YNAB:-52300:2026-11-25:1"             // the Shell purchase on Visa Rewards
)

var diffCases = []diffCase{
	{tool: "plans_status", args: `{}`, cli: []string{"plans", "status"}},
	{tool: "plans_status", args: `{"month":"2026-12"}`, cli: []string{"plans", "status", "--month", "2026-12"}},
	{tool: "plans_status", args: `{"month":"2026-13"}`, cli: []string{"plans", "status", "--month", "2026-13"}, wantError: `rejected: invalid month "2026-13": use current, YYYY-MM, or YYYY-MM-01`},
	{tool: "plans_get", args: `{}`, cli: []string{"plans", "get"}},
	{tool: "plans_list", args: `{}`, cli: []string{"plans", "list", "--limit", "40"}},
	{tool: "plans_list", args: `{"limit":1,"offset":1}`, cli: []string{"plans", "list", "--limit", "2"}, skip: 1},
	{tool: "plans_list", args: `{"all":true}`, cli: []string{"plans", "list", "--all"}},

	{tool: "accounts_list", args: `{"closed":true}`, cli: []string{"accounts", "list", "--closed", "--limit", "40"}},
	{tool: "accounts_list", args: `{"limit":2,"offset":2}`, cli: []string{"accounts", "list", "--limit", "4"}, skip: 2},
	{tool: "accounts_list", args: `{"limit":0}`, cli: []string{"accounts", "list", "--limit", "0"}},
	{tool: "accounts_list", args: `{"all":true}`, cli: []string{"accounts", "list", "--all"}},
	{tool: "accounts_list", args: `{"all":true,"limit":3}`, cli: []string{"accounts", "list", "--all", "--limit", "3"}, wantError: "invalid_arguments: limit and all cannot be combined; give one"},
	{tool: "accounts_list", args: `{"limit":-1}`, cli: []string{"accounts", "list", "--limit", "-1"}, wantError: "invalid_arguments: limit: minimum: -1 is less than 0", cliError: "--limit must be zero or greater"},
	{tool: "accounts_list", args: `{"limit":2.5}`, cli: []string{"accounts", "list", "--limit", "2.5"}, wantError: "invalid_arguments: limit: type: 2.5 has type \"number\", want \"integer\"", cliError: `invalid argument "2.5" for "--limit" flag: must be an integer`},
	{tool: "accounts_list", args: `{"limit":1000001}`, noCLI: "the command takes any limit; the server bounds it so offset plus limit cannot overflow", wantError: "invalid_arguments: limit: maximum: 1000001 is greater than 1000000"},
	{tool: "accounts_list", args: `{"offset":1000001}`, noCLI: "offset is the server's own argument", wantError: "invalid_arguments: offset: maximum: 1000001 is greater than 1000000"},
	{tool: "accounts_list", args: `{"full":true}`, cli: []string{"accounts", "list", "--limit", "40"}},
	{tool: "accounts_get", args: `{"account":"visa rewards"}`, cli: []string{"accounts", "get", "visa rewards"}},
	{tool: "accounts_get", args: `{"account":"Old Credit Union"}`, cli: []string{"accounts", "get", "Old Credit Union"}},
	{tool: "accounts_get", args: `{"account":"Chequing"}`, cli: []string{"accounts", "get", "Chequing"}, wantError: `rejected: account "Chequing" not found; closest names: "Checking", "Savings", "Cash", "Car Loan", "Brokerage"`},
	{tool: "accounts_create", args: `{"name":"Travel Card","type":"creditCard","balance":-250.4,"dry_run":true}`,
		cli: []string{"accounts", "create", "Travel Card", "--type", "creditCard", "--balance", "-250.4", "--dry-run"}},
	{tool: "accounts_create", args: `{"name":"Travel Card","type":"creditCard","balance":-250.4}`,
		cli: []string{"accounts", "create", "Travel Card", "--type", "creditCard", "--balance", "-250.4"}},
	{tool: "accounts_create", args: `{"name":"checking","type":"checking","balance":0}`,
		cli: []string{"accounts", "create", "checking", "--type", "checking", "--balance", "0"}, wantError: `rejected: an account named "Checking" already exists (00000002-0000-4000-8000-000000000001)`},
	{tool: "accounts_create", args: `{"name":"House","type":"mortgage","balance":0}`, cli: []string{"accounts", "create", "House", "--type", "mortgage", "--balance", "0"},
		cliError: `invalid argument "mortgage" for "--type" flag: invalid --type value "mortgage": must be checking, savings, cash, creditCard, otherAsset, otherLiability`, wantError: "invalid_arguments: type: enum: mortgage does not equal any of: [checking savings cash creditCard otherAsset otherLiability]"},

	{tool: "categories_list", args: `{}`, cli: []string{"categories", "list", "--limit", "40"}},
	{tool: "categories_list", args: `{"month":"2026-12","hidden":true,"limit":10,"offset":5}`,
		cli: []string{"categories", "list", "--month", "2026-12", "--hidden", "--limit", "15"}, skip: 5},
	{tool: "categories_list", args: `{"all":true}`, cli: []string{"categories", "list", "--all"}},
	{tool: "categories_list", args: `{"limit":0}`, cli: []string{"categories", "list", "--limit", "0"}},
	{tool: "categories_get", args: `{"category":"groceries"}`, cli: []string{"categories", "get", "groceries"}},
	{tool: "categories_get", args: `{"category":"Bills: Electric","month":"2026-12"}`, cli: []string{"categories", "get", "Bills: Electric", "--month", "2026-12"}},
	{tool: "categories_get", args: `{"category":"Grocerys"}`, cli: []string{"categories", "get", "Grocerys"}, wantError: `rejected: category "Grocerys" not found; closest names: "Everyday: Groceries", "Bills: Rent", "Bills: Electric", "Bills: Water", "Bills: Phone"`},
	{tool: "categories_create", args: `{"name":"Water Heater","group":"Bills","note":"tank","target_amount":600,"target_date":"2027-06","dry_run":true}`,
		cli: []string{"categories", "create", "Water Heater", "--group", "Bills", "--note", "tank", "--target", "600", "--target-date", "2027-06", "--dry-run"}},
	{tool: "categories_create", args: `{"name":"Ski Trip","group":"Savings Goals","target_amount":1200,"target_frequency":"yearly","target_date":"2027-01-15","needs_whole_amount":true}`,
		cli: []string{"categories", "create", "Ski Trip", "--group", "Savings Goals", "--target", "1200", "--target-frequency", "yearly", "--target-date", "2027-01-15", "--needs-whole-amount"}},
	{tool: "categories_create", args: `{"name":"rent","group":"Bills"}`, cli: []string{"categories", "create", "rent", "--group", "Bills"}, wantError: `rejected: group "Bills" already has a category named "Rent" (00000004-0000-4000-8000-000000000002)`},
	{tool: "categories_create", args: `{"name":"Tolls","group":"Bills","target_frequency":"monthly"}`,
		cli: []string{"categories", "create", "Tolls", "--group", "Bills", "--target-frequency", "monthly"}, wantError: "rejected: target_frequency requires target_amount on create"},
	{tool: "categories_update", args: `{"category":"Groceries","target_amount":600,"dry_run":true}`,
		cli: []string{"categories", "update", "Groceries", "--target", "600", "--dry-run"}},
	{tool: "categories_update", args: `{"category":"Bills: Internet","name":"Fiber","note":"","needs_whole_amount":false}`,
		cli: []string{"categories", "update", "Bills: Internet", "--name", "Fiber", "--note", "", "--needs-whole-amount=false"}},
	{tool: "categories_update", args: `{"category":"Rent","target_frequency":"monthly","target_date":"2027-01","dry_run":true}`,
		cli: []string{"categories", "update", "Rent", "--target-frequency", "monthly", "--target-date", "2027-01", "--dry-run"}},
	{tool: "categories_update", args: `{"category":"Coffee","group":"Everyday","target_frequency":"weekly"}`,
		cli: []string{"categories", "update", "Coffee", "--group", "Everyday", "--target-frequency", "weekly"}},
	{tool: "categories_update", args: `{"category":"Vacation","no_target":true}`, cli: []string{"categories", "update", "Vacation", "--no-target"}},
	{tool: "categories_update", args: `{"category":"Dining Out","target_frequency":"monthly"}`,
		cli: []string{"categories", "update", "Dining Out", "--target-frequency", "monthly"}, wantError: `rejected: category "Dining Out" has no target to repeat; give target_amount with target_frequency`},
	{tool: "categories_update", args: `{"category":"Vacation","no_target":true,"target_amount":5}`,
		cli: []string{"categories", "update", "Vacation", "--no-target", "--target", "5"}, wantError: "invalid_arguments: no_target and target_amount cannot be combined; give one"},
	{tool: "categories_update", args: `{"category":"Vacation","no_target":true,"target_date":"2027-01"}`,
		cli: []string{"categories", "update", "Vacation", "--no-target", "--target-date", "2027-01"}, wantError: "invalid_arguments: no_target and target_date cannot be combined; give one"},
	{tool: "categories_update", args: `{"category":"Vacation","no_target":true,"target_frequency":"monthly"}`,
		cli: []string{"categories", "update", "Vacation", "--no-target", "--target-frequency", "monthly"}, wantError: "invalid_arguments: no_target and target_frequency cannot be combined; give one"},
	{tool: "categories_update", args: `{"category":"Vacation","no_target":true,"needs_whole_amount":true}`,
		cli: []string{"categories", "update", "Vacation", "--no-target", "--needs-whole-amount"}, wantError: "invalid_arguments: no_target and needs_whole_amount cannot be combined; give one"},

	{tool: "category_groups_list", args: `{"hidden":true}`, cli: []string{"category-groups", "list", "--hidden", "--limit", "40"}},
	{tool: "category_groups_list", args: `{"limit":2,"offset":1}`, cli: []string{"category-groups", "list", "--limit", "3"}, skip: 1},
	{tool: "category_groups_list", args: `{"all":true}`, cli: []string{"category-groups", "list", "--all"}},
	{tool: "category_groups_create", args: `{"name":"Kids","dry_run":true}`, cli: []string{"category-groups", "create", "Kids", "--dry-run"}},
	{tool: "category_groups_create", args: `{"name":"Kids"}`, cli: []string{"category-groups", "create", "Kids"}},
	{tool: "category_groups_create", args: `{"name":"bills"}`, cli: []string{"category-groups", "create", "bills"}, wantError: `rejected: a category group named "Bills" already exists (00000003-0000-4000-8000-000000000003)`},
	{tool: "category_groups_create", args: `{"name":"` + strings.Repeat("g", 51) + `"}`, cli: []string{"category-groups", "create", strings.Repeat("g", 51)},
		cliError: "NAME is 51 characters; the API allows at most 50", wantError: `invalid_arguments: name: maxLength: "ggggggggggggggggggggggggggggggggggggggggggggggggggg" contains 51 Unicode code points, more than 50`},
	{tool: "category_groups_rename", args: `{"group":"Fun","name":"Leisure","dry_run":true}`, cli: []string{"category-groups", "rename", "Fun", "Leisure", "--dry-run"}},
	{tool: "category_groups_rename", args: `{"group":"fun","name":"Leisure"}`, cli: []string{"category-groups", "rename", "fun", "Leisure"}},
	{tool: "category_groups_rename", args: `{"group":"Credit Card Payments","name":"Cards"}`,
		cli: []string{"category-groups", "rename", "Credit Card Payments", "Cards"}, wantError: `rejected: group "Credit Card Payments" belongs to the API; it is not renamed`},

	{tool: "money_movements_list", args: `{}`, cli: []string{"money-movements", "list", "--limit", "40"}},
	{tool: "money_movements_list", args: `{"month":"2026-08","limit":3,"offset":2}`, cli: []string{"money-movements", "list", "--month", "2026-08", "--limit", "5"}, skip: 2},
	{tool: "money_movements_list", args: `{"all":true}`, cli: []string{"money-movements", "list", "--all"}},

	{tool: "months_list", args: `{}`, cli: []string{"months", "list", "--limit", "40"}},
	{tool: "months_list", args: `{"limit":2,"offset":2}`, cli: []string{"months", "list", "--limit", "4"}, skip: 2},
	{tool: "months_list", args: `{"all":true}`, cli: []string{"months", "list", "--all"}},
	{tool: "months_get", args: `{}`, cli: []string{"months", "get"}},
	{tool: "months_get", args: `{"month":"2026-09"}`, cli: []string{"months", "get", "2026-09"}},
	{tool: "months_get", args: `{"month":"2026-13"}`, cli: []string{"months", "get", "2026-13"}, wantError: `rejected: invalid month "2026-13": use current, YYYY-MM, or YYYY-MM-01`},

	{tool: "months_assign", args: `{"category":"Groceries","amount":800,"dry_run":true}`, cli: []string{"months", "assign", "Groceries", "800", "--dry-run"}},
	{tool: "months_assign", args: `{"category":"Groceries","amount":25,"add":true,"month":"2026-11"}`,
		cli: []string{"months", "assign", "Groceries", "25", "--add", "--month", "2026-11"}},
	{tool: "months_assign", args: `{"category":"Dining Out","amount":-10}`, cli: []string{"months", "assign", "--", "Dining Out", "-10"}},
	{tool: "months_assign", args: `{"category":"Groceries","amount":5,"subtract":true}`, cli: []string{"months", "assign", "Groceries", "5", "--subtract"}},
	{tool: "months_assign", args: `{"category":"Groceries","amount":5,"add":true,"subtract":true}`,
		cli: []string{"months", "assign", "Groceries", "5", "--add", "--subtract"}, wantError: "invalid_arguments: add and subtract cannot be combined; give one"},
	{tool: "months_assign", args: `{"category":"Groceries","amount":-5,"add":true}`, cli: []string{"months", "assign", "--add", "--", "Groceries", "-5"}, wantError: "rejected: add and subtract take a positive amount"},
	{tool: "months_move", args: `{"amount":50,"from":"Vacation","to":"Groceries","dry_run":true}`,
		cli: []string{"months", "move", "50", "--from", "Vacation", "--to", "Groceries", "--dry-run"}},
	{tool: "months_move", args: `{"amount":50,"from":"Vacation","to":"Groceries","dry_run":true,"offset":1}`,
		cli: []string{"months", "move", "50", "--from", "Vacation", "--to", "Groceries", "--dry-run"}, skip: 1},
	{tool: "months_move", args: `{"amount":25,"from":"Groceries","to":"ready-to-assign","month":"2026-11"}`,
		cli:         []string{"months", "move", "25", "--from", "Groceries", "--to", "ready-to-assign", "--month", "2026-11"},
		wantDetails: `{"month":"2026-11","source":{"id":"00000004-0000-4000-8000-000000000009","name":"Everyday: Groceries","available_before":59.81,"available_after":34.81},"changes":[],"total":25}`},
	{tool: "months_move", args: `{"amount":100,"from":"Dining Out","to":"Entertainment","force":true}`,
		cli: []string{"months", "move", "100", "--from", "Dining Out", "--to", "Entertainment", "--force"}},
	{tool: "months_move", args: `{"amount":100,"from":"Dining Out","to":"Groceries"}`,
		cli: []string{"months", "move", "100", "--from", "Dining Out", "--to", "Groceries"}, wantError: "rejected: no money moved: Everyday: Dining Out has -$37.50 available in 2026-11, less than the $100.00 needed; move less, or take it from another source with from; force takes it anyway and leaves Everyday: Dining Out negative"},
	{tool: "months_move", args: `{"amount":0,"from":"Vacation","to":"Groceries"}`, cli: []string{"months", "move", "0", "--from", "Vacation", "--to", "Groceries"}, cliError: "AMOUNT must be positive", wantError: "invalid_arguments: amount: exclusiveMinimum: 0 is less than or equal to 0"},
	{tool: "months_move", args: `{"amount":50,"from":"Vacation","to":"Groceries","offset":1}`, noCLI: "offset is the server's own argument", wantError: "invalid_arguments: offset pages a dry-run preview; set dry_run, or leave offset out"},
	{tool: "months_cover", args: `{"category":"Dining Out","from":"Vacation","dry_run":true}`,
		cli: []string{"months", "cover", "Dining Out", "--from", "Vacation", "--dry-run"}},
	{tool: "months_cover", args: `{"category":"Entertainment","from":"ready-to-assign","month":"2026-11"}`,
		cli:         []string{"months", "cover", "Entertainment", "--from", "ready-to-assign", "--month", "2026-11"},
		wantDetails: `{"month":"2026-11","source":{"name":"ready to assign","available_before":1501.53,"available_after":1396.82},"changes":[{"id":"00000004-0000-4000-8000-00000000000f","name":"Fun: Entertainment","assigned_before":100,"assigned_after":204.71,"change":104.71}],"total":104.71}`},
	{tool: "months_cover", args: `{"category":"Groceries","from":"Vacation"}`, cli: []string{"months", "cover", "Groceries", "--from", "Vacation"}},
	{tool: "months_cover", args: `{"category":"Household Supplies","from":"Coffee"}`,
		cli: []string{"months", "cover", "Household Supplies", "--from", "Coffee"}, wantError: "rejected: no money moved: Savings Goals: Coffee has $26.74 available in 2026-11, less than the $112.80 needed; take it from another source with from; force takes it anyway and leaves Savings Goals: Coffee negative"},
	{tool: "months_cover", args: `{"category":"Household Supplies","from":"Coffee","force":true}`,
		cli: []string{"months", "cover", "Household Supplies", "--from", "Coffee", "--force"}},
	{tool: "months_cover", args: `{"category":"Dining Out","from":"Vacation","dry_run":true,"offset":1}`,
		cli: []string{"months", "cover", "Dining Out", "--from", "Vacation", "--dry-run"}, skip: 1},
	{tool: "months_fund", args: `{"all_underfunded":true,"force":true,"dry_run":true}`, cli: []string{"months", "fund", "--all-underfunded", "--force", "--dry-run"}},
	{tool: "months_fund", args: `{"all_underfunded":true,"force":true,"dry_run":true,"offset":3}`,
		cli: []string{"months", "fund", "--all-underfunded", "--force", "--dry-run"}, skip: 3},
	{tool: "months_fund", args: `{"categories":["Bills: Electric","Groceries"],"from":"Emergency Fund"}`,
		cli:         []string{"months", "fund", "Bills: Electric", "Groceries", "--from", "Emergency Fund"},
		wantDetails: `{"month":"2026-11","source":{"id":"00000004-0000-4000-8000-000000000014","name":"Savings Goals: Emergency Fund","available_before":15200,"available_after":15138.51},"changes":[{"id":"00000004-0000-4000-8000-000000000003","name":"Bills: Electric","assigned_before":120,"assigned_after":131.49,"change":11.49},{"id":"00000004-0000-4000-8000-000000000009","name":"Everyday: Groceries","assigned_before":750,"assigned_after":800,"change":50}],"total":61.49}`},
	{tool: "months_fund", args: `{"categories":["Rent"],"dry_run":true}`, cli: []string{"months", "fund", "Rent", "--dry-run"}},
	{tool: "months_fund", args: `{"categories":["Bills: Electric"],"month":"2026-12","dry_run":true}`,
		cli: []string{"months", "fund", "Bills: Electric", "--month", "2026-12", "--dry-run"}},
	{tool: "months_fund", args: `{"all_underfunded":true}`, cli: []string{"months", "fund", "--all-underfunded"}, wantError: "rejected: no money moved: ready to assign has $1,501.53 available in 2026-11, less than the $11,545.62 needed; fund fewer categories, or take it from another source with from; force takes it anyway and leaves ready to assign negative"},
	{tool: "months_fund", args: `{"categories":["Groceries"],"all_underfunded":true}`, cli: []string{"months", "fund", "Groceries", "--all-underfunded"}, wantError: "rejected: give categories or all_underfunded, not both"},

	{tool: "payees_list", args: `{"unused":true}`, cli: []string{"payees", "list", "--unused", "--limit", "40"}},
	{tool: "payees_list", args: `{"limit":5,"offset":5}`, cli: []string{"payees", "list", "--limit", "10"}, skip: 5},
	{tool: "payees_list", args: `{"all":true}`, cli: []string{"payees", "list", "--all"}},
	{tool: "payees_list", args: `{}`, cli: []string{"payees", "list", "--limit", "40"}},
	{tool: "payees_list", args: `{"limit":5,"offset":10}`, cli: []string{"payees", "list", "--limit", "15"}, skip: 10},
	{tool: "categories_list", args: `{"limit":3,"offset":3}`, cli: []string{"categories", "list", "--limit", "6"}, skip: 3},
	{tool: "scheduled_list", args: `{"limit":1}`, cli: []string{"scheduled", "list", "--limit", "1"}},
	{tool: "months_list", args: `{"limit":0}`, cli: []string{"months", "list", "--limit", "0"}},
	{tool: "payees_get", args: `{"payee":"transfer : savings"}`, cli: []string{"payees", "get", "transfer : savings"}},
	{tool: "payees_get", args: `{"payee":"Costco"}`, cli: []string{"payees", "get", "Costco"}},
	{tool: "payees_get", args: `{"payee":"Costko"}`, cli: []string{"payees", "get", "Costko"}, wantError: `rejected: payee "Costko" not found; closest names: "Costco", "Petco", "Venmo", "Comcast", "Chevron"`},
	{tool: "payees_create", args: `{"name":"Bike Shop","dry_run":true}`, cli: []string{"payees", "create", "Bike Shop", "--dry-run"}},
	{tool: "payees_create", args: `{"name":"Bike Shop"}`, cli: []string{"payees", "create", "Bike Shop"}},
	{tool: "payees_create", args: `{"name":"costco"}`, cli: []string{"payees", "create", "costco"}, wantError: `rejected: a payee named "Costco" already exists (00000005-0000-4000-8000-000000000033)`},
	{tool: "payees_rename", args: `{"payee":"Old Gym","name":"Former Gym","dry_run":true}`, cli: []string{"payees", "rename", "Old Gym", "Former Gym", "--dry-run"}},
	{tool: "payees_rename", args: `{"payee":"old gym","name":"Former Gym"}`, cli: []string{"payees", "rename", "old gym", "Former Gym"}},
	{tool: "payees_rename", args: `{"payee":"Transfer : Savings","name":"Piggy Bank"}`,
		cli: []string{"payees", "rename", "Transfer : Savings", "Piggy Bank"}, wantError: `rejected: payee "Transfer : Savings" is a transfer payee; its name follows its account`},

	{tool: "reports_funding", args: `{}`, cli: []string{"reports", "funding", "--limit", "40"}},
	{tool: "reports_funding", args: `{"month":"2026-12","underfunded":true}`, cli: []string{"reports", "funding", "--month", "2026-12", "--underfunded", "--limit", "40"}},
	{tool: "reports_funding", args: `{"limit":2,"offset":2}`, cli: []string{"reports", "funding", "--limit", "4"}, skip: 2},
	{tool: "reports_funding", args: `{"all":true}`, cli: []string{"reports", "funding", "--all"}},
	{tool: "reports_spending", args: `{}`, cli: []string{"reports", "spending", "--limit", "40"}},
	{tool: "reports_spending", args: `{"by":"payee","since":"2026-09-01","until":"2026-10-31","limit":5}`,
		cli: []string{"reports", "spending", "--by", "payee", "--since", "2026-09-01", "--until", "2026-10-31", "--limit", "5"}},
	{tool: "reports_spending", args: `{"account":"Visa Rewards","month":"2026-10","limit":3,"offset":1}`,
		cli: []string{"reports", "spending", "--account", "Visa Rewards", "--month", "2026-10", "--limit", "4"}, skip: 1,
		wantDetails: `{"since":"2026-10-01","until":"2026-10-31","transactions":41,"outflows":-2366.28,"inflows":0,"net":-2366.28}`},
	{tool: "reports_spending", args: `{"all":true,"by":"category","since":"2026-11-01"}`, cli: []string{"reports", "spending", "--all", "--by", "category", "--since", "2026-11-01"}},
	{tool: "reports_spending", args: `{"month":"2026-10","since":"2026-10-01"}`, cli: []string{"reports", "spending", "--month", "2026-10", "--since", "2026-10-01"}, wantError: "invalid_arguments: month and since cannot be combined; give one"},
	{tool: "reports_spending", args: `{"month":"2026-10","until":"2026-10-21"}`, cli: []string{"reports", "spending", "--month", "2026-10", "--until", "2026-10-21"}, wantError: "invalid_arguments: month and until cannot be combined; give one"},

	{tool: "scheduled_list", args: `{}`, cli: []string{"scheduled", "list", "--limit", "40"}},
	{tool: "scheduled_list", args: `{"limit":2,"offset":3}`, cli: []string{"scheduled", "list", "--limit", "5"}, skip: 3},
	{tool: "scheduled_list", args: `{"all":true}`, cli: []string{"scheduled", "list", "--all"}},
	{tool: "scheduled_get", args: `{"id":"` + rentDueID + `"}`, cli: []string{"scheduled", "get", rentDueID}},
	{tool: "scheduled_get", args: `{"id":"00000008-0000-4000-8000-ffffffffffff"}`, cli: []string{"scheduled", "get", "00000008-0000-4000-8000-ffffffffffff"}, wantError: `api_error: not found: scheduled transaction 00000008-0000-4000-8000-ffffffffffff (the API said "Scheduled transaction 00000008-0000-4000-8000-ffffffffffff not found")`},

	{tool: "transactions_list", args: `{}`, cli: []string{"transactions", "list", "--limit", "40"}},
	{tool: "transactions_list", args: `{"since":"2026-11-01","category":"Groceries","limit":3,"offset":2}`,
		cli: []string{"transactions", "list", "--since", "2026-11-01", "--category", "Groceries", "--limit", "5"}, skip: 2,
		wantDetails: `{"since":"2026-11-01","matching_lines_only":true,"total":-690.19}`},
	{tool: "transactions_list", args: `{"unapproved":true,"min_amount":-50,"max_amount":0,"cleared":"uncleared"}`,
		cli: []string{"transactions", "list", "--unapproved", "--min", "-50", "--max", "0", "--cleared", "uncleared", "--limit", "40"}},
	{tool: "transactions_list", args: `{"all":true,"account":"checking","month":"2026-10"}`,
		cli: []string{"transactions", "list", "--all", "--account", "checking", "--month", "2026-10"}},
	{tool: "transactions_list", args: `{"payee":"Amazon","until":"2026-11-30","uncategorized":false,"flag":"none","memo":""}`,
		cli: []string{"transactions", "list", "--payee", "Amazon", "--until", "2026-11-30", "--flag", "none", "--memo", "", "--limit", "40"}},
	{tool: "transactions_list", args: `{"uncategorized":true,"memo":"FORGOT"}`, cli: []string{"transactions", "list", "--uncategorized", "--memo", "FORGOT", "--limit", "40"}},
	{tool: "transactions_list", args: `{"import_id":"` + shellImportID + `"}`, cli: []string{"transactions", "list", "--import-id", shellImportID, "--limit", "40"}},
	{tool: "transactions_list", args: `{"payee":"Nobody Ever"}`, cli: []string{"transactions", "list", "--payee", "Nobody Ever"}, wantError: `rejected: payee "Nobody Ever" not found; closest names: "City Water", "Uber", "Old Gym", "Corner Deli", "Home Depot"`},
	{tool: "transactions_get", args: `{"id":"` + amazonSplitID + `"}`, cli: []string{"transactions", "get", amazonSplitID}},
	{tool: "transactions_get", args: `{"id":"` + steamID + `"}`, cli: []string{"transactions", "get", steamID}},
	{tool: "transactions_get", args: `{"id":"` + missingID + `"}`, cli: []string{"transactions", "get", missingID}, wantError: `api_error: not found: transaction 00000006-0000-4000-8000-ffffffffffff (the API said "Transaction 00000006-0000-4000-8000-ffffffffffff not found")`},
	{tool: "transactions_review", args: `{}`, cli: []string{"transactions", "review", "--limit", "40"}},
	{tool: "transactions_review", args: `{"limit":3,"offset":3}`, cli: []string{"transactions", "review", "--limit", "6"}, skip: 3},
	{tool: "transactions_review", args: `{"all":true}`, cli: []string{"transactions", "review", "--all"}},

	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-12.34,"payee":"Brand New Bakery","category":"Groceries","memo":"rolls","dry_run":true}`,
		cli: []string{"transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-12.34", "--payee", "Brand New Bakery", "--category", "Groceries", "--memo", "rolls", "--dry-run"}},
	{tool: "transactions_create", args: `{"account":"Visa Rewards","date":"yesterday","amount":-100,"payee":"Costco","approved":true,"splits":[{"category":"Groceries","amount":-60},{"category":"Household Supplies","amount":-40,"memo":"towels: paper"}]}`,
		cli: []string{"transactions", "create", "--account", "Visa Rewards", "--date", "yesterday", "--amount", "-100", "--payee", "Costco", "--approved", "--split", "Groceries=-60", "--split", "Household Supplies=-40:towels: paper"}},
	{tool: "transactions_create", args: `{"account":"Checking","date":"2026-11-20","amount":-50,"transfer_to":"Savings","cleared":"cleared"}`,
		cli: []string{"transactions", "create", "--account", "Checking", "--date", "2026-11-20", "--amount", "-50", "--transfer-to", "Savings", "--cleared", "cleared"}},
	{tool: "transactions_create", args: `{"account":"Cash","date":"2026-11-24","amount":-9.75,"payee":"Corner Deli","category":"Dining Out","flag":"green","import_id":"bench:1","approved":false}`,
		cli: []string{"transactions", "create", "--account", "Cash", "--date", "2026-11-24", "--amount", "-9.75", "--payee", "Corner Deli", "--category", "Dining Out", "--flag", "green", "--import-id", "bench:1", "--approved=false"}},
	{tool: "transactions_create", args: `{"account":"Visa Rewards","date":"today","amount":-52.3,"payee":"Shell","import_id":"` + shellImportID + `"}`,
		cli: []string{"transactions", "create", "--account", "Visa Rewards", "--date", "today", "--amount", "-52.3", "--payee", "Shell", "--import-id", shellImportID}, wantError: `rejected: nothing created: import id "YNAB:-52300:2026-11-25:1" is already on transaction 00000006-0000-4000-8000-000000000113 (2026-11-25, Shell, -$52.30); see it with transactions_get {"id":"00000006-0000-4000-8000-000000000113"}`},
	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-10,"category":"Groceries","splits":[{"category":"Groceries","amount":-6},{"category":"Coffee","amount":-4}]}`,
		cli: []string{"transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-10", "--category", "Groceries", "--split", "Groceries=-6", "--split", "Coffee=-4"}, wantError: "rejected: splits and category cannot be combined; a split's lines carry the categories"},
	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-10,"payee":"Costco","transfer_to":"Savings"}`,
		cli: []string{"transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-10", "--payee", "Costco", "--transfer-to", "Savings"}, wantError: "invalid_arguments: payee and transfer_to cannot be combined; give one"},

	{tool: "transactions_approve", args: `{"all_unapproved":true,"dry_run":true}`, cli: []string{"transactions", "approve", "--all-unapproved", "--dry-run"}},
	{tool: "transactions_approve", args: `{"all_unapproved":true,"dry_run":true,"offset":2}`, cli: []string{"transactions", "approve", "--all-unapproved", "--dry-run"}, skip: 2},
	{tool: "transactions_approve", args: `{"all_unapproved":true,"account":"Visa Rewards"}`, cli: []string{"transactions", "approve", "--all-unapproved", "--account", "Visa Rewards"}},
	{tool: "transactions_approve", args: `{"ids":["` + amazonID + `"]}`, cli: []string{"transactions", "approve", amazonID}},
	{tool: "transactions_approve", args: `{}`, cli: []string{"transactions", "approve"}, wantError: "rejected: give at least one transaction ID or all_unapproved"},
	{tool: "transactions_approve", args: `{"all_unapproved":true,"offset":2}`, noCLI: "offset is the server's own argument", wantError: "invalid_arguments: offset pages a dry-run preview; set dry_run, or leave offset out"},
	{tool: "transactions_categorize", args: `{"all_uncategorized":true,"category":"Dining Out","dry_run":true}`,
		cli: []string{"transactions", "categorize", "--all-uncategorized", "--category", "Dining Out", "--dry-run"}},
	{tool: "transactions_categorize", args: `{"all_uncategorized":true,"category":"Dining Out","dry_run":true,"offset":1}`,
		cli: []string{"transactions", "categorize", "--all-uncategorized", "--category", "Dining Out", "--dry-run"}, skip: 1},
	{tool: "transactions_categorize", args: `{"ids":["` + venmoID + `"],"category":"Fun: Entertainment"}`,
		cli: []string{"transactions", "categorize", venmoID, "--category", "Fun: Entertainment"}},
	{tool: "transactions_categorize", args: `{"ids":["` + venmoID + `"],"category":"Credit Card Payments: Visa Rewards"}`,
		cli: []string{"transactions", "categorize", venmoID, "--category", "Credit Card Payments: Visa Rewards"}, wantError: `rejected: category "Credit Card Payments: Visa Rewards" is a credit card payment category, which the API ignores on a transaction; record a card payment as a transfer with transfer_to of transactions_create or transactions_update`},
	{tool: "transactions_clear", args: `{"ids":["` + amazonID + `","` + wholeFoodsID + `"],"dry_run":true}`, cli: []string{"transactions", "clear", amazonID, wholeFoodsID, "--dry-run"}},
	{tool: "transactions_clear", args: `{"ids":["` + amazonID + `","` + wholeFoodsID + `"],"dry_run":true,"offset":1}`,
		cli: []string{"transactions", "clear", amazonID, wholeFoodsID, "--dry-run"}, skip: 1},
	{tool: "transactions_clear", args: `{"ids":["` + amazonID + `"]}`, cli: []string{"transactions", "clear", amazonID}},
	{tool: "transactions_clear", args: `{"ids":["` + chevronID + `"]}`, cli: []string{"transactions", "clear", chevronID}, wantError: "rejected: transaction 00000006-0000-4000-8000-000000000085 is reconciled; force marks it cleared, which undoes the reconciliation in the app"},
	{tool: "transactions_clear", args: `{"ids":["` + chevronID + `"],"force":true}`, cli: []string{"transactions", "clear", chevronID, "--force"}},
	{tool: "transactions_unclear", args: `{"ids":["` + venmoID + `","` + chevronID + `"],"force":true,"dry_run":true}`,
		cli: []string{"transactions", "unclear", venmoID, chevronID, "--force", "--dry-run"}},
	{tool: "transactions_unclear", args: `{"ids":["` + venmoID + `","` + chevronID + `"],"force":true,"dry_run":true,"offset":1}`,
		cli: []string{"transactions", "unclear", venmoID, chevronID, "--force", "--dry-run"}, skip: 1},
	{tool: "transactions_unclear", args: `{"ids":["` + venmoID + `"]}`, cli: []string{"transactions", "unclear", venmoID}},
	{tool: "transactions_unclear", args: `{"ids":["` + chevronID + `"]}`, cli: []string{"transactions", "unclear", chevronID}, wantError: "rejected: transaction 00000006-0000-4000-8000-000000000085 is reconciled; force marks it uncleared, which undoes the reconciliation in the app"},
	{tool: "transactions_flag", args: `{"ids":["` + amazonID + `"],"flag":"purple","dry_run":true}`, cli: []string{"transactions", "flag", amazonID, "--flag", "purple", "--dry-run"}},
	{tool: "transactions_flag", args: `{"ids":["` + amazonID + `","` + wholeFoodsID + `"],"flag":"purple","dry_run":true,"offset":1}`,
		cli: []string{"transactions", "flag", amazonID, wholeFoodsID, "--flag", "purple", "--dry-run"}, skip: 1},
	{tool: "transactions_flag", args: `{"ids":["` + amazonID + `","` + wholeFoodsID + `"],"flag":"none"}`, cli: []string{"transactions", "flag", amazonID, wholeFoodsID, "--flag", "none"}},
	{tool: "transactions_flag", args: `{"ids":["` + amazonID + `"],"flag":"pink"}`, cli: []string{"transactions", "flag", amazonID, "--flag", "pink"},
		cliError: `invalid argument "pink" for "--flag" flag: invalid --flag value "pink": must be red, orange, yellow, green, blue, purple, none`, wantError: "invalid_arguments: flag: enum: pink does not equal any of: [red orange yellow green blue purple none]"},
	{tool: "transactions_update", args: `{"ids":["` + amazonID + `"],"memo":"returns","dry_run":true}`, cli: []string{"transactions", "update", amazonID, "--memo", "returns", "--dry-run"}},
	{tool: "transactions_update", args: `{"ids":["` + amazonID + `","` + wholeFoodsID + `"],"memo":"returns","dry_run":true,"offset":1}`,
		cli: []string{"transactions", "update", amazonID, wholeFoodsID, "--memo", "returns", "--dry-run"}, skip: 1},
	{tool: "transactions_update", args: `{"ids":["` + blueBottleID + `"],"payee":"Blue Bottle","category":"Coffee","approved":true,"cleared":"cleared","flag":"blue","date":"2026-11-24","amount":-7.5,"memo":"latte"}`,
		cli: []string{"transactions", "update", blueBottleID, "--payee", "Blue Bottle", "--category", "Coffee", "--approved", "--cleared", "cleared", "--flag", "blue", "--date", "2026-11-24", "--amount", "-7.5", "--memo", "latte"}},
	{tool: "transactions_update", args: `{"ids":["` + acmeID + `"],"account":"Savings"}`, cli: []string{"transactions", "update", acmeID, "--account", "Savings"}},
	{tool: "transactions_update", args: `{"ids":["` + steamID + `"],"transfer_to":"Savings"}`, cli: []string{"transactions", "update", steamID, "--transfer-to", "Savings"}},
	{tool: "transactions_update", args: `{"ids":["` + steamID + `"],"payee":"Steam","transfer_to":"Savings"}`,
		cli: []string{"transactions", "update", steamID, "--payee", "Steam", "--transfer-to", "Savings"}, wantError: "invalid_arguments: payee and transfer_to cannot be combined; give one"},
	{tool: "transactions_update", args: `{"ids":["` + steamID + `"]}`, cli: []string{"transactions", "update", steamID}, wantError: "rejected: give at least one field to change, such as memo or category"},
	{tool: "transactions_update", args: `{"ids":["` + venmoID + `"],"splits":[{"category":"Dining Out","amount":-30},{"category":"Entertainment","amount":-15,"memo":"tickets"}],"dry_run":true}`,
		cli: []string{"transactions", "update", venmoID, "--split", "Dining Out=-30", "--split", "Entertainment=-15:tickets", "--dry-run"}},
	{tool: "transactions_update", args: `{"ids":["` + venmoID + `"],"splits":[{"category":"Dining Out","amount":-30},{"category":"Entertainment","amount":-15,"memo":"tickets"}]}`,
		cli: []string{"transactions", "update", venmoID, "--split", "Dining Out=-30", "--split", "Entertainment=-15:tickets"}},
	{tool: "transactions_update", args: `{"ids":["` + venmoID + `"],"splits":[{"category":"Dining Out","amount":-30},{"category":"Entertainment","amount":-10}]}`,
		cli: []string{"transactions", "update", venmoID, "--split", "Dining Out=-30", "--split", "Entertainment=-10"}, wantError: "rejected: split lines total -$40.00 but transaction 00000006-0000-4000-8000-000000000012's amount is -$45.00"},
	{tool: "transactions_update", args: `{"ids":["` + amazonSplitID + `"],"splits":[{"category":"Hobbies","amount":-40},{"category":"Dining Out","amount":-8.66}]}`,
		cli: []string{"transactions", "update", amazonSplitID, "--split", "Hobbies=-40", "--split", "Dining Out=-8.66"}, wantError: "rejected: transaction 00000006-0000-4000-8000-00000000010a is already a split; the API cannot change its lines"},
	{tool: "transactions_update", args: `{"ids":["` + venmoID + `","` + acmeID + `"],"splits":[{"category":"Dining Out","amount":-30},{"category":"Entertainment","amount":-15}]}`,
		cli: []string{"transactions", "update", venmoID, acmeID, "--split", "Dining Out=-30", "--split", "Entertainment=-15"}, wantError: "rejected: splits takes one transaction; name one ID"},
	{tool: "transactions_update", args: `{"ids":["` + venmoID + `"],"category":"Dining Out","splits":[{"category":"Dining Out","amount":-30},{"category":"Entertainment","amount":-15}]}`,
		cli: []string{"transactions", "update", venmoID, "--category", "Dining Out", "--split", "Dining Out=-30", "--split", "Entertainment=-15"}, wantError: "invalid_arguments: splits and category cannot be combined; give one"},
	{tool: "transactions_delete", args: `{"id":"` + amazonID + `","dry_run":true}`, cli: []string{"transactions", "delete", amazonID, "--dry-run"}},
	{tool: "transactions_delete", args: `{"id":"` + amazonID + `"}`, cli: []string{"transactions", "delete", amazonID}},
	{tool: "transactions_delete", args: `{"id":"` + amazonSplitID + `"}`, cli: []string{"transactions", "delete", amazonSplitID}},
	{tool: "transactions_delete", args: `{"id":"` + missingID + `"}`, cli: []string{"transactions", "delete", missingID}, wantError: `api_error: not found: transaction 00000006-0000-4000-8000-ffffffffffff (the API said "Transaction 00000006-0000-4000-8000-ffffffffffff not found")`},
	{tool: "transactions_import", args: `{"dry_run":true}`, cli: []string{"transactions", "import", "--dry-run"}},
	{tool: "transactions_import", args: `{}`, cli: []string{"transactions", "import"}},

	// full returns each record as the command prints it.
	{tool: "categories_list", args: `{"full":true,"limit":5}`, cli: []string{"categories", "list", "--limit", "5"}},
	{tool: "payees_list", args: `{"full":true,"limit":5,"offset":5}`, cli: []string{"payees", "list", "--limit", "10"}, skip: 5},
	{tool: "scheduled_list", args: `{"full":true}`, cli: []string{"scheduled", "list", "--limit", "40"}},
	{tool: "transactions_list", args: `{"full":true,"account":"Visa Rewards"}`, cli: []string{"transactions", "list", "--account", "Visa Rewards", "--limit", "40"}},
	{tool: "transactions_review", args: `{"full":true}`, cli: []string{"transactions", "review", "--limit", "40"}},

	// Values that look like flags, splits, or command lines stay as given.
	{tool: "payees_get", args: `{"payee":"--costco"}`, cli: []string{"payees", "get", "--", "--costco"},
		wantError: `rejected: payee "--costco" not found; closest names: "Costco", "Petco", "Comcast", "Target", "Venmo"`},
	{tool: "categories_get", args: `{"category":"--target-date=2027-01"}`, cli: []string{"categories", "get", "--", "--target-date=2027-01"},
		wantError: `rejected: category "--target-date=2027-01" not found; closest names: "Bills: Internet", "Fun: Entertainment", "Credit Card Payments: Visa Rewards", "Bills: Rent", "Bills: Water"`},
	{tool: "categories_get", args: `{"category":"Fun: a--b"}`, cli: []string{"categories", "get", "Fun: a--b"},
		wantError: `rejected: category "Fun: a--b" not found; closest names: "Fun: Gym", "Fun: Hobbies", "Bills: Rent", "Bills: Water", "Bills: Internet"`},
	{tool: "payees_get", args: `{"payee":"ynab transactions list"}`, cli: []string{"payees", "get", "ynab transactions list"},
		wantError: `rejected: payee "ynab transactions list" not found; closest names: "Transfer : Cash", "Ally Bank Interest", "Transfer : Savings", "Delta Air Lines", "Thai Basil"`},
	{tool: "transactions_list", args: `{"payee":"--memo"}`, cli: []string{"transactions", "list", "--payee", "--memo"},
		wantError: `rejected: payee "--memo" not found; closest names: "Venmo", "PG&E", "Shell", "Uber", "Petco"`},
	{tool: "transactions_list", args: `{"memo":"a=b: --c ynab x"}`, cli: []string{"transactions", "list", "--memo", "a=b: --c ynab x", "--limit", "40"}},
	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-5,"payee":"--New=Shop: ynab x","memo":"--memo=1: ynab payees list","dry_run":true}`,
		cli: []string{"transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-5", "--payee", "--New=Shop: ynab x", "--memo", "--memo=1: ynab payees list", "--dry-run"}},

	// Refusals added with the fixes of this round.
	{tool: "transactions_get", args: `{"id":""}`, cli: []string{"transactions", "get", ""}, wantError: `invalid_arguments: id: minLength: "" contains 0 Unicode code points, fewer than 1`, cliError: "an ID is empty; give each ID in full"},
	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-10,"splits":[{"category":"Coffee","amount":-10}],"dry_run":true}`,
		cli:       []string{"transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-10", "--split", "Coffee=-10", "--dry-run"},
		wantError: "invalid_arguments: splits: minItems: array length 1 is less than 2", cliError: "a split needs two or more --split lines; for one category, use --category"},
	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-10,"splits":[{"category":"Fun=Games","amount":-5},{"category":"Coffee","amount":-5}]}`,
		cli:       []string{"transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-10", "--split", "Fun=Games=-5", "--split", "Coffee=-5"},
		wantError: `invalid_arguments: splits: splits/items: splits/items/properties/category: pattern: "Fun=Games" does not match regular expression "^[^=]*$"`,
		cliError:  `category "Fun" not found; closest names: "Bills: Rent", "Fun: Gym", "Bills: Phone", "Everyday: Pets", "Bills: Water"`},
	{tool: "transactions_create", args: `{"account":"Checking","date":"2026-12-01","amount":-10,"payee":"Costco","dry_run":true}`,
		cli:       []string{"transactions", "create", "--account", "Checking", "--date", "2026-12-01", "--amount", "-10", "--payee", "Costco", "--dry-run"},
		wantError: "rejected: date 2026-12-01 is after today, 2026-11-25; the API refuses future dates"},
	{tool: "transactions_update", args: `{"ids":["` + venmoID + `"],"splits":[{"category":"Coffee","amount":-45}]}`,
		cli:       []string{"transactions", "update", venmoID, "--split", "Coffee=-45"},
		wantError: "invalid_arguments: splits: minItems: array length 1 is less than 2", cliError: "a split needs two or more --split lines; for one category, use --category"},
	{tool: "transactions_update", args: `{"ids":[""],"memo":"x"}`, cli: []string{"transactions", "update", "", "--memo", "x"}, wantError: `invalid_arguments: ids: ids/items: minLength: "" contains 0 Unicode code points, fewer than 1`, cliError: "an ID is empty; give each ID in full"},
	// A target that stays yearly keeps its date; one that becomes yearly needs a date.
	{tool: "categories_update", args: `{"category":"Car Insurance","target_frequency":"yearly"}`, cli: []string{"categories", "update", "Car Insurance", "--target-frequency", "yearly"}},
	{tool: "categories_update", args: `{"category":"Groceries","target_frequency":"yearly"}`, cli: []string{"categories", "update", "Groceries", "--target-frequency", "yearly"},
		wantError: "rejected: a yearly target needs target_date, the date it is due each year"},
	// Text that is not an ID is refused before any request.
	{tool: "transactions_get", args: `{"id":"../x"}`, cli: []string{"transactions", "get", "../x"}, wantError: `rejected: "../x" is not an ID; an ID is never . or .. and has no /, \, ?, #, %, spaces, or control characters`},
	{tool: "transactions_delete", args: `{"id":"x?y=1"}`, cli: []string{"transactions", "delete", "x?y=1"}, wantError: `rejected: "x?y=1" is not an ID; an ID is never . or .. and has no /, \, ?, #, %, spaces, or control characters`},
	{tool: "scheduled_get", args: `{"id":"."}`, cli: []string{"scheduled", "get", "."}, wantError: `rejected: "." is not an ID; an ID is never . or .. and has no /, \, ?, #, %, spaces, or control characters`},
	{tool: "transactions_update", args: `{"ids":["a b"],"memo":"x"}`, cli: []string{"transactions", "update", "a b", "--memo", "x"}, wantError: `rejected: "a b" is not an ID; an ID is never . or .. and has no /, \, ?, #, %, spaces, or control characters`},
	{tool: "transactions_clear", args: `{"ids":["a%2Fb"]}`, cli: []string{"transactions", "clear", "a%2Fb"}, wantError: `rejected: "a%2Fb" is not an ID; an ID is never . or .. and has no /, \, ?, #, %, spaces, or control characters`},
	// Schema refusals the audit driver found, each refused by the command too.
	{tool: "accounts_create", args: `{"name":"","type":"cash","balance":0}`, cli: []string{"accounts", "create", "", "--type", "cash", "--balance", "0"},
		wantError: `invalid_arguments: name: minLength: "" contains 0 Unicode code points, fewer than 1`, cliError: "NAME must not be empty"},
	{tool: "months_fund", args: `{"categories":[]}`, cli: []string{"months", "fund"},
		wantError: "invalid_arguments: categories: minItems: array length 0 is less than 1", cliError: "give at least one category or --all-underfunded"},
	{tool: "reports_spending", args: `{"by":"Payee"}`, cli: []string{"reports", "spending", "--by", "Payee"},
		wantError: "invalid_arguments: by: enum: Payee does not equal any of: [category payee]",
		cliError:  `invalid argument "Payee" for "--by" flag: invalid --by value "Payee": must be category, payee`},
	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-5,"import_id":"` + strings.Repeat("i", 37) + `"}`,
		cli:       []string{"transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-5", "--import-id", strings.Repeat("i", 37)},
		wantError: `invalid_arguments: import_id: maxLength: "iiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiii" contains 37 Unicode code points, more than 36`,
		cliError:  "--import-id is 37 characters; the API allows at most 36"},
	{tool: "categories_update", args: `{"category":"Car Insurance","target_frequency":"monthly"}`,
		cli:       []string{"categories", "update", "Car Insurance", "--target-frequency", "monthly"},
		wantError: "rejected: category \"Car Insurance\" has a target of $1,440.00 yearly; changing how often it repeats changes what the amount means, so give target_amount with target_frequency monthly"},
}

// diffFixture is the MCP fixture with a second fake for the command line.
type diffFixture struct {
	*mcpFixture
	cliFake *fakeynab.Server
	cliURL  string
	cliDeps dependencies
	specs   map[string]mcpSpec
}

func newDiffFixture(t *testing.T, protocol string) *diffFixture {
	t.Helper()
	f := &diffFixture{mcpFixture: newMCPFixture(t, protocol)}
	f.cliFake = fakeynab.New(fakeynab.Options{Now: f.deps.now()})
	api := httptest.NewServer(f.cliFake)
	t.Cleanup(api.Close)
	f.cliURL = api.URL
	f.cliDeps = f.deps
	f.cliDeps.baseURL = api.URL + "/v1"
	specs, err := mcpSpecs(f.cliDeps)
	if err != nil {
		t.Fatal(err)
	}
	f.specs = map[string]mcpSpec{}
	for _, spec := range specs {
		f.specs[spec.tool.Name] = spec
	}
	return f
}

// loggedCall is one request a fake logged.
type loggedCall struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Query  string          `json:"query"`
	Body   json.RawMessage `json:"body"`
	Status int             `json:"status"`
}

func fetch(t *testing.T, url string) []byte {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func requestLog(t *testing.T, base string) []loggedCall {
	t.Helper()
	var log []loggedCall
	if err := json.Unmarshal(fetch(t, base+"/_fake/requests"), &log); err != nil {
		t.Fatal(err)
	}
	return log
}

// diffResult is a successful call's result as its text carries it.
type diffResult struct {
	Summary    string            `json:"summary"`
	Details    json.RawMessage   `json:"details"`
	Matched    *int              `json:"matched"`
	Returned   *int              `json:"returned"`
	HasMore    *bool             `json:"hasMore"`
	NextOffset *int              `json:"nextOffset"`
	Notices    []string          `json:"notices"`
	Records    []json.RawMessage `json:"records"`
}

// suiteCounts is what one protocol's run of the suite covered, written to
// the summary file.
type suiteCounts struct {
	Cases     int            `json:"cases"`
	Failed    []string       `json:"failed"`
	Tools     int            `json:"tools"`
	Arguments int            `json:"arguments"`
	ByKind    map[string]int `json:"byKind"`
	Requests  int            `json:"requestsCompared"`
	Paged     int            `json:"collectionsPaged"`
}

// TestMCPCallsMatchTheCommandLine is the differential suite, run under
// the stateless 2026-07-28 revision and under 2025-11-25 with the
// initialize handshake. It fails when an exposed tool or one of its
// arguments has no case, when a write tool lacks a dry run or a write,
// or when a mutually exclusive group is never given together.
// YNAB_MCP_SUITE_SUMMARY names a file for a JSON summary of the run.
func TestMCPCallsMatchTheCommandLine(t *testing.T) {
	summary := map[string]*suiteCounts{}
	for _, protocol := range []string{"2026-07-28", "2025-11-25"} {
		counts := &suiteCounts{Failed: []string{}, ByKind: map[string]int{}}
		summary[protocol] = counts
		t.Run(protocol, func(t *testing.T) {
			f := newDiffFixture(t, protocol)
			if got, want := slices.Sorted(maps.Keys(f.tools)), exposedToolNames(); !slices.Equal(got, want) {
				t.Fatalf("tools/list = %v\nthe registry exposes %v", got, want)
			}
			covered := map[string]map[string]bool{}
			kinds := map[string][]string{}
			for _, c := range diffCases {
				name := c.tool + " " + c.args
				passed := t.Run(name, func(t *testing.T) {
					kind, requests := f.compare(t, c)
					kinds[c.tool] = append(kinds[c.tool], kind)
					counts.ByKind[kind]++
					counts.Requests += requests
				})
				counts.Cases++
				if !passed {
					counts.Failed = append(counts.Failed, name)
				}
				var given map[string]any
				if err := json.Unmarshal([]byte(c.args), &given); err == nil {
					if covered[c.tool] == nil {
						covered[c.tool] = map[string]bool{}
					}
					for key := range given {
						covered[c.tool][key] = true
					}
				}
			}
			counts.Tools, counts.Arguments = f.checkCoverage(t, covered, kinds)
			for _, name := range slices.Sorted(maps.Keys(f.tools)) {
				if f.collection(name) {
					t.Run("paging "+name, func(t *testing.T) { f.pageThrough(t, name) })
					counts.Paged++
				}
			}
		})
	}
	if path := os.Getenv("YNAB_MCP_SUITE_SUMMARY"); path != "" {
		text, err := json.MarshalIndent(summary, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(text, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func exposedToolNames() []string {
	var names []string
	for _, path := range mcpExposedPaths() {
		names = append(names, mcpToolName(path))
	}
	return slices.Sorted(slices.Values(names))
}

// collection reports whether a tool lists records, from its output schema.
func (f *diffFixture) collection(name string) bool {
	properties, _ := f.tools[name].OutputSchema.(map[string]any)["properties"].(map[string]any)
	_, ok := properties["hasMore"]
	return ok
}

// cliArgs completes a case's command line as a script would write it.
func (f *diffFixture) cliArgs(c diffCase) []string {
	words := slices.Clone(c.cli)
	var operands []string
	if i := slices.Index(words, "--"); i >= 0 {
		words, operands = words[:i:i], slices.Clone(words[i:])
	}
	format := "--jsonl"
	if command, _, err := newRoot(f.cliDeps).Find(words); err == nil && command.Flags().Lookup("json") != nil {
		format = "--json"
	}
	words = append(words, format)
	if !f.tools[c.tool].Annotations.ReadOnlyHint && !slices.Contains(words, "--dry-run") {
		words = append(words, "--allow-writes")
	}
	return append(words, operands...)
}

// runCLI runs a command line against the command line's fake and returns
// what it printed and the summary, details, and match count it noted.
func (f *diffFixture) runCLI(args []string) (cliRun, runNote) {
	root := newRoot(f.cliDeps)
	var stdout, stderr bytes.Buffer
	var note runNote
	root.SetArgs(args)
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	err := root.ExecuteContext(withRunNote(context.Background(), &note))
	return cliRun{stdout: stdout.String(), stderr: stderr.String(), err: err}, note
}

// compare runs one case both ways and checks every observable. It returns
// the case's kind and how many requests it compared.
func (f *diffFixture) compare(t *testing.T, c diffCase) (string, int) {
	t.Helper()
	tool, ok := f.tools[c.tool]
	if !ok {
		t.Fatalf("tools/list lacks %s", c.tool)
	}
	f.fake.Reset()
	f.cliFake.Reset()
	seed := fetch(t, f.cliURL+"/_fake/state")

	result := f.call(t, c.tool, c.args)
	text := resultText(t, result)
	callLog := requestLog(t, f.fakeURL)
	callState := fetch(t, f.fakeURL+"/_fake/state")

	if c.cli == nil || c.cliError != "" {
		if !result.IsError || text != c.wantError {
			t.Errorf("result = isError %t, %q\nwant the error %q", result.IsError, text, c.wantError)
		}
		if len(callLog) > 0 || !bytes.Equal(callState, seed) {
			t.Errorf("a call the server refuses sent %d requests or changed the fake", len(callLog))
		}
		if c.cli == nil {
			if c.noCLI == "" {
				t.Errorf("a case without a command line must say why in noCLI")
			}
			return "refused by the server", 0
		}
		// The fourth difference: the schema refused it, and the command
		// must refuse the same input without writing.
		args := f.cliArgs(c)
		run, _ := f.runCLI(args)
		if run.err == nil || run.err.Error() != c.cliError {
			t.Errorf("ynab %s: err %v\nwant the refusal %q", strings.Join(args, " "), run.err, c.cliError)
		}
		cliLog := requestLog(t, f.cliURL)
		if slices.ContainsFunc(cliLog, func(call loggedCall) bool { return call.Method != http.MethodGet }) || !bytes.Equal(fetch(t, f.cliURL+"/_fake/state"), seed) {
			t.Errorf("the command wrote or changed the fake while refusing: %+v", cliLog)
		}
		return "refused by both", 0
	}

	args := f.cliArgs(c)
	run, note := f.runCLI(args)
	cliLog := requestLog(t, f.cliURL)
	cliState := fetch(t, f.cliURL+"/_fake/state")
	compared := f.compareRequests(t, c.tool, callLog, cliLog)
	if !bytes.Equal(callState, cliState) {
		t.Errorf("the fakes' end states differ:\ncall    %s\ncommand %s", callState, cliState)
	}

	if run.err != nil || c.wantError != "" {
		if run.err == nil || !result.IsError {
			t.Fatalf("ynab %s: err %v; call isError %t: %s", strings.Join(args, " "), run.err, result.IsError, text)
		}
		if text != c.wantError {
			t.Errorf("error text =\n%q\nwant\n%q", text, c.wantError)
		}
		category, _, _ := strings.Cut(strings.SplitN(text, "\n", 2)[0], ": ")
		if want := errorCategory(run.err); category != want {
			t.Errorf("category %s, but the command's failure (exit %d) is %s", category, status.Code(run.err), want)
		}
		compareFailure(t, text, args, run, note)
		return "refusal", compared
	}
	if result.IsError {
		t.Fatalf("result is an error: %s", text)
	}

	// The structured result carries every record; the text copy is checked
	// against it.
	var got diffResult
	structured, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(structured, &got); err != nil {
		t.Fatalf("structuredContent is not the result: %v\n%s", err, structured)
	}
	var inText diffResult
	if err := json.Unmarshal([]byte(text), &inText); err != nil {
		t.Fatalf("text content is not the result JSON: %v\n%s", err, text)
	}
	f.compareRecords(t, c, args, run.stdout, got.Records, inText.Records)
	checkTextCopy(t, tool, text, structured)
	checkNotices(t, got.Notices, run.stderr, got.Summary)
	if got.Summary != note.summary {
		t.Errorf("summary %q, the command noted %q", got.Summary, note.summary)
	}
	if want, _ := json.Marshal(note.details); note.details != nil && !sameJSON(t, got.Details, want) {
		t.Errorf("details %s, the command noted %s", got.Details, want)
	}
	if c.wantDetails != "" && !sameJSON(t, got.Details, []byte(c.wantDetails)) {
		t.Errorf("details %s\nwant %s", got.Details, c.wantDetails)
	}
	if f.collection(c.tool) {
		if got.Matched == nil || note.matched == nil || *got.Matched != *note.matched || got.Returned == nil || *got.Returned != len(got.Records) {
			t.Errorf("matched %v and returned %v; the command matched %v and the call returned %d records", got.Matched, got.Returned, note.matched, len(got.Records))
		}
		// A listing's summary counts every match, not the page.
		if count, _, ok := strings.Cut(got.Summary, " "); ok && c.tool != "reports_funding" && got.Matched != nil {
			if n, err := strconv.Atoi(count); err == nil && n != *got.Matched {
				t.Errorf("summary %q counts %d, but %d matched", got.Summary, n, *got.Matched)
			}
		}
		var envelope struct {
			HasMore bool `json:"hasMore"`
		}
		_ = json.Unmarshal([]byte(run.stdout), &envelope)
		if got.HasMore == nil || *got.HasMore != envelope.HasMore {
			t.Errorf("hasMore %v, the command printed %t", got.HasMore, envelope.HasMore)
		}
	}
	if got.Summary != "" {
		f.cliFake.Reset()
		human, _ := f.runCLI(slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--json" || arg == "--jsonl" }))
		if !slices.Contains(strings.Split(human.stdout, "\n"), got.Summary) && !strings.Contains(human.stderr, got.Summary) {
			t.Errorf("summary %q is not a line of the human output:\n%s", got.Summary, human.stdout)
		}
	}

	writes := slices.ContainsFunc(callLog, func(call loggedCall) bool { return call.Method != http.MethodGet })
	switch {
	case tool.Annotations.ReadOnlyHint:
		if writes {
			t.Errorf("readOnlyHint is true, but the call wrote")
		}
		return "read", compared
	case slices.Contains(args, "--dry-run"):
		if writes || !bytes.Equal(callState, seed) {
			t.Errorf("a dry run wrote or changed the fake")
		}
		return "dry run", compared
	case !writes && strings.HasPrefix(got.Summary, "nothing to"):
		return "nothing to write", compared
	default:
		if !writes {
			t.Errorf("readOnlyHint is false, but the call sent no writes")
		}
		return "write", compared
	}
}

// compareRequests checks that the call made the command's requests in
// order, less the command's own plan lookup.
func (f *diffFixture) compareRequests(t *testing.T, tool string, call, command []loggedCall) int {
	t.Helper()
	isPlans := func(r loggedCall) bool { return r.Method == http.MethodGet && r.Path == "/v1/plans" }
	if tool != "plans_list" && tool != "plans_get" && len(command) > 0 {
		if slices.ContainsFunc(call, isPlans) {
			t.Errorf("the call asked the plans endpoint; the server resolved the plan at start")
		}
		if len(command) == 0 || !isPlans(command[0]) {
			t.Fatalf("the command did not start with its plan lookup: %+v", command)
		}
		command = command[1:]
	}
	if len(call) != len(command) {
		t.Errorf("the call made %d requests, the command %d:\ncall    %+v\ncommand %+v", len(call), len(command), call, command)
		return 0
	}
	for i := range call {
		a, b := call[i], command[i]
		if a.Method != b.Method || a.Path != b.Path || a.Query != b.Query || a.Status != b.Status || !bytes.Equal(a.Body, b.Body) {
			t.Errorf("request %d differs:\ncall    %s %s?%s %s -> %d\ncommand %s %s?%s %s -> %d", i, a.Method, a.Path, a.Query, a.Body, a.Status, b.Method, b.Path, b.Query, b.Body, b.Status)
		}
	}
	return len(call)
}

// compareFailure checks what a failed call's text carries besides its
// first line against the failed command: the records it printed before
// failing, its stderr lines as notices, and no summary, since a failed
// command notes none.
func compareFailure(t *testing.T, text string, args []string, run cliRun, note runNote) {
	t.Helper()
	var records []json.RawMessage
	var notices []string
	lines := strings.Split(text, "\n")
	for i := 1; i < len(lines); i++ {
		switch line := lines[i]; {
		case line == "Records the command applied before the failure:" && i+1 < len(lines):
			i++
			if err := json.Unmarshal([]byte(lines[i]), &records); err != nil {
				t.Fatalf("the applied records are not JSON: %v\n%s", err, lines[i])
			}
		case strings.HasPrefix(line, "Notice: "):
			notices = append(notices, strings.TrimPrefix(line, "Notice: "))
		default:
			t.Errorf("unexpected line %d of the error text: %q", i, line)
		}
	}
	var want []json.RawMessage
	if strings.TrimSpace(run.stdout) != "" {
		want = cliRecords(t, args, run.stdout)
	}
	if len(records) != len(want) {
		t.Fatalf("the error text holds %d applied records, the command printed %d", len(records), len(want))
	}
	for i := range want {
		if !sameJSON(t, records[i], want[i]) {
			t.Errorf("applied record %d =\n%s\nthe command printed\n%s", i, records[i], want[i])
		}
	}
	checkNotices(t, notices, run.stderr, note.summary)
	if note.summary != "" {
		t.Errorf("the failed command noted the summary %q, which the error text does not carry", note.summary)
	}
}

// compareRecords checks the call's records against the command's after
// the case's skip: equal values once the tool's brief fields are dropped
// from the command's, and in the text copy, which keeps the server's
// bytes, the same field order.
func (f *diffFixture) compareRecords(t *testing.T, c diffCase, args []string, stdout string, got, inText []json.RawMessage) {
	t.Helper()
	want := cliRecords(t, args, stdout)
	want = want[min(c.skip, len(want)):]
	if len(got) != len(want) {
		t.Fatalf("records = %d, ynab %s printed %d after skipping %d", len(got), strings.Join(args, " "), len(want), c.skip)
	}
	brief := diffBrief[c.tool]
	if strings.Contains(c.args, `"full":true`) {
		// Whole records: no field is dropped, and the text keeps the
		// command's bytes.
		for i := range want {
			if !sameJSON(t, got[i], want[i]) {
				t.Errorf("record %d =\n%s\nynab printed\n%s", i, got[i], want[i])
			}
			if i < len(inText) && !bytes.Equal(compact(t, inText[i]), compact(t, want[i])) {
				t.Errorf("record %d in the text =\n%s\nynab printed\n%s", i, inText[i], want[i])
			}
		}
		return
	}
	for i := range want {
		var gotValue, wantValue map[string]any
		if err := json.Unmarshal(got[i], &gotValue); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(want[i], &wantValue); err != nil {
			t.Fatal(err)
		}
		for _, path := range brief {
			dropPath(wantValue, strings.Split(path, "."))
		}
		if !reflect.DeepEqual(gotValue, wantValue) {
			t.Errorf("record %d =\n%s\nynab printed, less %v,\n%s", i, got[i], brief, want[i])
		}
		if i >= len(inText) {
			continue
		}
		wantKeys := slices.DeleteFunc(topKeys(t, want[i]), func(key string) bool { return slices.Contains(brief, key) })
		if gotKeys := topKeys(t, inText[i]); !slices.Equal(gotKeys, wantKeys) {
			t.Errorf("record %d fields are in the order %v, the command's %v", i, gotKeys, wantKeys)
		}
	}
}

func dropPath(value any, path []string) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			dropPath(item, path)
		}
	case map[string]any:
		if len(path) == 1 {
			delete(v, path[0])
		} else if next, ok := v[path[0]]; ok {
			dropPath(next, path[1:])
		}
	}
}

// topKeys are a JSON object's keys in order.
func topKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key.(string))
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

func (f *diffFixture) spec(t *testing.T, tool string) mcpSpec {
	t.Helper()
	spec, ok := f.specs[tool]
	if !ok {
		t.Fatalf("no spec for %s", tool)
	}
	return spec
}

// checkCoverage fails for an exposed tool or argument without a case, a
// write tool without both a dry run and a write, and an exclusive group
// never given together. It returns the tools and arguments covered.
func (f *diffFixture) checkCoverage(t *testing.T, covered map[string]map[string]bool, kinds map[string][]string) (tools, arguments int) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(f.tools)) {
		tool := f.tools[name]
		if len(kinds[name]) == 0 {
			t.Errorf("%s has no case", name)
			continue
		}
		tools++
		properties, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		for _, argument := range slices.Sorted(maps.Keys(properties)) {
			if !covered[name][argument] {
				t.Errorf("%s argument %s has no case", name, argument)
				continue
			}
			arguments++
		}
		if tool.Annotations.ReadOnlyHint {
			if !slices.Contains(kinds[name], "read") {
				t.Errorf("%s has no successful case", name)
			}
		} else if !slices.Contains(kinds[name], "dry run") || !slices.Contains(kinds[name], "write") {
			t.Errorf("%s has cases %v; a write tool needs a dry run and a write", name, kinds[name])
		}
		for _, group := range f.spec(t, name).exclusive {
			givesAll := func(c diffCase) bool {
				return c.wantError != "" && !slices.ContainsFunc(group, func(member string) bool { return !strings.Contains(c.args, `"`+member+`"`) })
			}
			// limit and all are one rule every collection shares, so one
			// case covers it.
			shared := slices.Equal(group, []string{"limit", "all"})
			if !slices.ContainsFunc(diffCases, func(c diffCase) bool { return (shared || c.tool == name) && givesAll(c) }) {
				t.Errorf("%s has no case giving %v together", name, group)
			}
		}
	}
	return tools, arguments
}

// pageThrough reads a collection tool page by page, two records a page or
// 30 for a long listing, and checks that the pages join into the
// command's whole listing, with matched the same on every page and
// nextOffset where the next page starts.
func (f *diffFixture) pageThrough(t *testing.T, name string) {
	t.Helper()
	f.fake.Reset()
	f.cliFake.Reset()
	path := f.spec(t, name).path
	args := append(slices.Clone(path), "--all", "--json")
	run, note := f.runCLI(args)
	if run.err != nil {
		t.Fatal(run.err)
	}
	want := cliRecords(t, args, run.stdout)
	var got []json.RawMessage
	offset, limit := 0, 2
	if len(want) > 40 {
		limit = 30
	}
	for page := 0; page < 100; page++ {
		var result diffResult
		if err := json.Unmarshal([]byte(resultText(t, f.call(t, name, fmt.Sprintf(`{"limit":%d,"offset":%d}`, limit, offset)))), &result); err != nil {
			t.Fatal(err)
		}
		if result.Matched == nil || *result.Matched != *note.matched {
			t.Fatalf("page at offset %d says matched %v, the command matched %d", offset, result.Matched, *note.matched)
		}
		got = append(got, result.Records...)
		if !*result.HasMore {
			break
		}
		if result.NextOffset == nil || *result.NextOffset != offset+len(result.Records) {
			t.Fatalf("page at offset %d has nextOffset %v after %d records", offset, result.NextOffset, len(result.Records))
		}
		offset = *result.NextOffset
	}
	if len(got) != len(want) || len(got) != *note.matched {
		t.Fatalf("pages hold %d records, the command listed %d and matched %d", len(got), len(want), *note.matched)
	}
	brief := diffBrief[name]
	for i := range want {
		var gotValue, wantValue map[string]any
		_ = json.Unmarshal(got[i], &gotValue)
		_ = json.Unmarshal(want[i], &wantValue)
		for _, field := range brief {
			dropPath(wantValue, strings.Split(field, "."))
		}
		if !reflect.DeepEqual(gotValue, wantValue) {
			t.Errorf("paged record %d =\n%s\nwant\n%s", i, got[i], want[i])
		}
	}
}

// sameJSON reports whether two JSON texts hold the same value.
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

// checkTextCopy validates the structured result against the tool's output
// schema as the client listed it, and checks the text copy: the same
// value when it fits the budget, or else under the budget with the
// structured records it keeps, in order, and a notice saying how to reach
// the rest.
func checkTextCopy(t *testing.T, tool *mcp.Tool, text string, structured []byte) {
	t.Helper()
	raw, err := json.Marshal(tool.OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, copy := range [][]byte{structured, []byte(text)} {
		var value any
		if err := json.Unmarshal(copy, &value); err != nil {
			t.Fatal(err)
		}
		if err := resolved.Validate(value); err != nil {
			t.Errorf("result does not match the output schema: %v\n%s", err, copy)
		}
	}
	if sameJSON(t, []byte(text), structured) {
		return
	}
	var full, cut diffResult
	_ = json.Unmarshal(structured, &full)
	_ = json.Unmarshal([]byte(text), &cut)
	if len(structured) <= mcpTextBudget || len(text) > mcpTextBudget {
		t.Errorf("the text copy differs from structuredContent: %d bytes of text, %d structured", len(text), len(structured))
	}
	for i := range cut.Records {
		if i >= len(full.Records) || !sameJSON(t, cut.Records[i], full.Records[i]) {
			t.Errorf("text record %d is not structured record %d", i, i)
		}
	}
	if !slices.ContainsFunc(cut.Notices, func(notice string) bool {
		return strings.HasPrefix(notice, "This text holds") || strings.HasPrefix(notice, "To stay under")
	}) {
		t.Errorf("a cut text copy has no notice saying how to reach the rest: %q", cut.Notices)
	}
}
