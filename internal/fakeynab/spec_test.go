package fakeynab_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
)

// specFields are the property names of the response schemas in the
// official OpenAPI spec, version 1.95.0
// (https://api.ynab.com/papi/open_api_spec.yaml), with allOf merged.
// They are copied from the spec rather than from the fake or the CLI.
var specFields = map[string]string{
	"User":                        "id",
	"PlanSummary":                 "id name last_modified_on first_month last_month date_format currency_format accounts",
	"PlanDetail":                  "id name last_modified_on first_month last_month date_format currency_format accounts payees payee_locations category_groups categories months transactions subtransactions scheduled_transactions scheduled_subtransactions",
	"Account":                     "id name type on_budget closed note balance cleared_balance uncleared_balance transfer_payee_id direct_import_linked direct_import_in_error last_reconciled_at debt_original_balance debt_interest_rates debt_minimum_payments debt_escrow_amounts deleted balance_formatted balance_currency cleared_balance_formatted cleared_balance_currency uncleared_balance_formatted uncleared_balance_currency",
	"CategoryGroup":               "id name hidden internal deleted",
	"CategoryGroupWithCategories": "id name hidden internal deleted categories",
	"CategoryBase":                "id category_group_id category_group_name name hidden internal original_category_group_id note budgeted activity balance goal_type goal_needs_whole_amount goal_day goal_cadence goal_cadence_frequency goal_creation_month goal_target goal_target_month goal_target_date goal_percentage_complete goal_months_to_budget goal_under_funded goal_overall_funded goal_overall_left goal_snoozed_at deleted",
	"Category":                    "id category_group_id category_group_name name hidden internal original_category_group_id note budgeted activity balance goal_type goal_needs_whole_amount goal_day goal_cadence goal_cadence_frequency goal_creation_month goal_target goal_target_month goal_target_date goal_percentage_complete goal_months_to_budget goal_under_funded goal_overall_funded goal_overall_left goal_snoozed_at deleted balance_formatted balance_currency activity_formatted activity_currency budgeted_formatted budgeted_currency goal_target_formatted goal_target_currency goal_under_funded_formatted goal_under_funded_currency goal_overall_funded_formatted goal_overall_funded_currency goal_overall_left_formatted goal_overall_left_currency",
	"Payee":                       "id name transfer_account_id deleted hidden categorization default_category_id",
	"TransactionSummaryBase":      "id date amount memo cleared approved flag_color flag_name account_id payee_id category_id transfer_account_id transfer_transaction_id matched_transaction_id import_id import_payee_name import_payee_name_original debt_transaction_type deleted",
	"TransactionDetail":           "id date amount memo cleared approved flag_color flag_name account_id payee_id category_id transfer_account_id transfer_transaction_id matched_transaction_id import_id import_payee_name import_payee_name_original debt_transaction_type deleted amount_formatted amount_currency account_name payee_name category_name subtransactions",
	"HybridTransaction":           "id date amount memo cleared approved flag_color flag_name account_id payee_id category_id transfer_account_id transfer_transaction_id matched_transaction_id import_id import_payee_name import_payee_name_original debt_transaction_type deleted amount_formatted amount_currency type parent_transaction_id account_name payee_name category_name",
	"SubTransactionBase":          "id transaction_id amount memo payee_id payee_name category_id category_name transfer_account_id transfer_transaction_id deleted",
	"SubTransaction":              "id transaction_id amount memo payee_id payee_name category_id category_name transfer_account_id transfer_transaction_id deleted amount_formatted amount_currency",
	"ScheduledTransactionDetail":  "id date_first date_next frequency amount memo flag_color flag_name account_id payee_id category_id transfer_account_id deleted amount_formatted amount_currency account_name payee_name category_name subtransactions",
	"ScheduledSubTransaction":     "id scheduled_transaction_id amount memo payee_id payee_name category_id category_name transfer_account_id deleted amount_formatted amount_currency",
	"MonthSummary":                "month note income budgeted activity to_be_budgeted age_of_money deleted income_formatted income_currency budgeted_formatted budgeted_currency activity_formatted activity_currency to_be_budgeted_formatted to_be_budgeted_currency",
	"MonthDetail":                 "month note income budgeted activity to_be_budgeted age_of_money deleted income_formatted income_currency budgeted_formatted budgeted_currency activity_formatted activity_currency to_be_budgeted_formatted to_be_budgeted_currency categories",
	"MonthDetailBase":             "month note income budgeted activity to_be_budgeted age_of_money deleted categories",
	"MoneyMovement":               "id month moved_at note money_movement_group_id performed_by_user_id from_category_id to_category_id amount amount_formatted amount_currency",
	"MoneyMovementGroup":          "id group_created_at month note performed_by_user_id",
	"ErrorDetail":                 "id name detail",
}

// specData are the data envelopes as required fields, then the optional
// ones, from the same spec.
var specData = map[string][2]string{
	"PlanSummaryResponse":      {"plans", "default_plan"},
	"AccountsResponse":         {"accounts server_knowledge", ""},
	"CategoriesResponse":       {"category_groups server_knowledge", ""},
	"MonthSummariesResponse":   {"months server_knowledge", ""},
	"TransactionsResponse":     {"server_knowledge transactions", ""},
	"SaveTransactionsResponse": {"server_knowledge transaction_ids", "transaction transactions duplicate_import_ids"},
	"SaveCategoryResponse":     {"category server_knowledge", ""},
	"PayeesResponse":           {"payees server_knowledge", ""},
}

func keysOf(t *testing.T, what string, value any) []string {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s is %T, want an object", what, value)
	}
	var keys []string
	for key := range object {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func checkSchema(t *testing.T, what, schema string, value any) {
	t.Helper()
	want := strings.Fields(specFields[schema])
	slices.Sort(want)
	if got := keysOf(t, what, value); !slices.Equal(got, want) {
		t.Errorf("%s fields differ from %s:\n got %v\nwant %v", what, schema, got, want)
	}
}

func checkEnvelope(t *testing.T, what, schema string, data any) {
	t.Helper()
	got := keysOf(t, what, data)
	required, optional := strings.Fields(specData[schema][0]), strings.Fields(specData[schema][1])
	for _, key := range required {
		if !slices.Contains(got, key) {
			t.Errorf("%s lacks required %s.data.%s", what, schema, key)
		}
	}
	for _, key := range got {
		if !slices.Contains(required, key) && !slices.Contains(optional, key) {
			t.Errorf("%s has %s, which %s.data does not define", what, key, schema)
		}
	}
}

func (f *fake) data(t *testing.T, method, path, body string) map[string]any {
	t.Helper()
	var data map[string]any
	f.ok(t, method, path, body, &data)
	return data
}

func first(t *testing.T, what string, value any) any {
	t.Helper()
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("%s is %v, want a non-empty array", what, value)
	}
	return list[0]
}

func field(value any, name string) any {
	object, _ := value.(map[string]any)
	return object[name]
}

func TestResponsesUseTheSpecFieldNames(t *testing.T) {
	f := start(t, fakeynab.Options{})
	s := f.snapshot(t)

	checkSchema(t, "user", "User", f.data(t, http.MethodGet, "/v1/user", "")["user"])
	plans := f.data(t, http.MethodGet, "/v1/plans?include_accounts=true", "")
	checkEnvelope(t, "plans", "PlanSummaryResponse", plans)
	checkSchema(t, "plans[0]", "PlanSummary", first(t, "plans", plans["plans"]))

	plan := f.data(t, http.MethodGet, f.plan, "")["plan"]
	checkSchema(t, "plan", "PlanDetail", plan)
	for name, schema := range map[string]string{
		"accounts": "Account", "payees": "Payee", "category_groups": "CategoryGroup", "categories": "CategoryBase",
		"months": "MonthDetailBase", "transactions": "TransactionSummaryBase", "subtransactions": "SubTransactionBase",
		"scheduled_transactions": "ScheduledTransactionDetail", "scheduled_subtransactions": "ScheduledSubTransaction",
	} {
		checkSchema(t, "plan."+name+"[0]", schema, first(t, "plan."+name, field(plan, name)))
	}
	checkSchema(t, "plan.months[0].categories[0]", "CategoryBase", first(t, "plan.months[0].categories", field(first(t, "plan.months", field(plan, "months")), "categories")))

	accounts := f.data(t, http.MethodGet, f.plan+"/accounts", "")
	checkEnvelope(t, "accounts", "AccountsResponse", accounts)
	checkSchema(t, "accounts[0]", "Account", first(t, "accounts", accounts["accounts"]))

	categories := f.data(t, http.MethodGet, f.plan+"/categories", "")
	checkEnvelope(t, "categories", "CategoriesResponse", categories)
	group := first(t, "category_groups", categories["category_groups"])
	checkSchema(t, "category_groups[0]", "CategoryGroupWithCategories", group)
	checkSchema(t, "category_groups[0].categories[0]", "Category", first(t, "categories", field(group, "categories")))

	months := f.data(t, http.MethodGet, f.plan+"/months", "")
	checkEnvelope(t, "months", "MonthSummariesResponse", months)
	checkSchema(t, "months[0]", "MonthSummary", first(t, "months", months["months"]))
	month := f.data(t, http.MethodGet, f.plan+"/months/current", "")["month"]
	checkSchema(t, "month", "MonthDetail", month)
	checkSchema(t, "month.categories[0]", "Category", first(t, "month.categories", field(month, "categories")))

	payees := f.data(t, http.MethodGet, f.plan+"/payees", "")
	checkEnvelope(t, "payees", "PayeesResponse", payees)
	checkSchema(t, "payees[0]", "Payee", first(t, "payees", payees["payees"]))

	transactions := f.data(t, http.MethodGet, f.plan+"/transactions", "")
	checkEnvelope(t, "transactions", "TransactionsResponse", transactions)
	for _, tx := range transactions["transactions"].([]any) {
		checkSchema(t, "transactions[]", "TransactionDetail", tx)
		if lines, _ := field(tx, "subtransactions").([]any); len(lines) > 0 {
			checkSchema(t, "transactions[].subtransactions[0]", "SubTransaction", lines[0])
			break
		}
	}
	hybrids := f.data(t, http.MethodGet, f.plan+"/categories/"+s.byName["Groceries"].ID+"/transactions", "")
	for _, tx := range hybrids["transactions"].([]any) {
		checkSchema(t, "category transactions[]", "HybridTransaction", tx)
	}

	scheduled := f.data(t, http.MethodGet, f.plan+"/scheduled_transactions", "")["scheduled_transactions"].([]any)
	for _, st := range scheduled {
		checkSchema(t, "scheduled_transactions[]", "ScheduledTransactionDetail", st)
		for _, line := range field(st, "subtransactions").([]any) {
			checkSchema(t, "scheduled_transactions[].subtransactions[]", "ScheduledSubTransaction", line)
		}
	}
	checkSchema(t, "money_movements[0]", "MoneyMovement", first(t, "money_movements", f.data(t, http.MethodGet, f.plan+"/money_movements", "")["money_movements"]))
	checkSchema(t, "money_movement_groups[0]", "MoneyMovementGroup", first(t, "money_movement_groups", f.data(t, http.MethodGet, f.plan+"/money_movement_groups", "")["money_movement_groups"]))

	created := f.data(t, http.MethodPost, f.plan+"/transactions", `{"transaction":{"account_id":"`+s.accounts["Cash"].ID+`","date":"2026-09-15","amount":-1000}}`)
	checkEnvelope(t, "created transaction", "SaveTransactionsResponse", created)
	checkSchema(t, "created transaction", "TransactionDetail", created["transaction"])
	saved := f.data(t, http.MethodPatch, f.plan+"/categories/"+s.byName["Water"].ID, `{"category":{"note":"meter"}}`)
	checkEnvelope(t, "saved category", "SaveCategoryResponse", saved)
	checkSchema(t, "saved category", "Category", saved["category"])

	_, raw := f.call(t, http.MethodGet, f.plan+"/transactions/missing", "")
	var failure map[string]any
	if err := json.Unmarshal(raw, &failure); err != nil {
		t.Fatal(err)
	}
	checkSchema(t, "error", "ErrorDetail", failure["error"])
}
