package fakeynab

import (
	"strconv"
	"strings"
	"time"
)

// The wire types mirror the response schemas of the official OpenAPI
// spec field for field, in the spec's order, including fields the CLI
// ignores and the *_formatted and *_currency companions of each amount.

type wireCurrencyFormat struct {
	ISOCode          string `json:"iso_code"`
	ExampleFormat    string `json:"example_format"`
	DecimalDigits    int    `json:"decimal_digits"`
	DecimalSeparator string `json:"decimal_separator"`
	SymbolFirst      bool   `json:"symbol_first"`
	GroupSeparator   string `json:"group_separator"`
	CurrencySymbol   string `json:"currency_symbol"`
	DisplaySymbol    bool   `json:"display_symbol"`
}

type wireDateFormat struct {
	Format string `json:"format"`
}

type wirePlanSummary struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	LastModifiedOn string              `json:"last_modified_on,omitempty"`
	FirstMonth     string              `json:"first_month"`
	LastMonth      string              `json:"last_month"`
	DateFormat     *wireDateFormat     `json:"date_format"`
	CurrencyFormat *wireCurrencyFormat `json:"currency_format"`
	Accounts       []wireAccount       `json:"accounts,omitempty"`
}

type wirePlanDetail struct {
	wirePlanSummary
	Accounts                 []wireAccount                `json:"accounts"`
	Payees                   []wirePayee                  `json:"payees"`
	PayeeLocations           []struct{}                   `json:"payee_locations"`
	CategoryGroups           []wireCategoryGroup          `json:"category_groups"`
	Categories               []wireCategoryBase           `json:"categories"`
	Months                   []wireMonthDetailBase        `json:"months"`
	Transactions             []wireTransactionSummaryBase `json:"transactions"`
	Subtransactions          []wireSubtransactionBase     `json:"subtransactions"`
	ScheduledTransactions    []wireScheduled              `json:"scheduled_transactions"`
	ScheduledSubtransactions []wireScheduledSub           `json:"scheduled_subtransactions"`
}

type wireAccount struct {
	ID                        string         `json:"id"`
	Name                      string         `json:"name"`
	Type                      string         `json:"type"`
	OnBudget                  bool           `json:"on_budget"`
	Closed                    bool           `json:"closed"`
	Note                      *string        `json:"note"`
	Balance                   int64          `json:"balance"`
	ClearedBalance            int64          `json:"cleared_balance"`
	UnclearedBalance          int64          `json:"uncleared_balance"`
	TransferPayeeID           *string        `json:"transfer_payee_id"`
	DirectImportLinked        bool           `json:"direct_import_linked"`
	DirectImportInError       bool           `json:"direct_import_in_error"`
	LastReconciledAt          *string        `json:"last_reconciled_at"`
	DebtOriginalBalance       *int64         `json:"debt_original_balance"`
	DebtInterestRates         map[string]int `json:"debt_interest_rates"`
	DebtMinimumPayments       map[string]int `json:"debt_minimum_payments"`
	DebtEscrowAmounts         map[string]int `json:"debt_escrow_amounts"`
	Deleted                   bool           `json:"deleted"`
	BalanceFormatted          string         `json:"balance_formatted"`
	BalanceCurrency           float64        `json:"balance_currency"`
	ClearedBalanceFormatted   string         `json:"cleared_balance_formatted"`
	ClearedBalanceCurrency    float64        `json:"cleared_balance_currency"`
	UnclearedBalanceFormatted string         `json:"uncleared_balance_formatted"`
	UnclearedBalanceCurrency  float64        `json:"uncleared_balance_currency"`
}

type wireCategoryGroup struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Hidden     bool           `json:"hidden"`
	Internal   bool           `json:"internal"`
	Deleted    bool           `json:"deleted"`
	Categories []wireCategory `json:"categories,omitempty"`
}

// wireCategoryGroupWithCategories always carries the categories array,
// even when empty, as the categories endpoint requires.
type wireCategoryGroupWithCategories struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Hidden     bool           `json:"hidden"`
	Internal   bool           `json:"internal"`
	Deleted    bool           `json:"deleted"`
	Categories []wireCategory `json:"categories"`
}

// wireCategoryBase is the spec's CategoryBase, which the plan export
// uses; wireCategory adds the formatted companions.
type wireCategoryBase struct {
	ID                      string  `json:"id"`
	CategoryGroupID         string  `json:"category_group_id"`
	CategoryGroupName       string  `json:"category_group_name"`
	Name                    string  `json:"name"`
	Hidden                  bool    `json:"hidden"`
	Internal                bool    `json:"internal"`
	OriginalCategoryGroupID *string `json:"original_category_group_id"`
	Note                    *string `json:"note"`
	Budgeted                int64   `json:"budgeted"`
	Activity                int64   `json:"activity"`
	Balance                 int64   `json:"balance"`
	GoalType                *string `json:"goal_type"`
	GoalNeedsWholeAmount    *bool   `json:"goal_needs_whole_amount"`
	GoalDay                 *int    `json:"goal_day"`
	GoalCadence             *int    `json:"goal_cadence"`
	GoalCadenceFrequency    *int    `json:"goal_cadence_frequency"`
	GoalCreationMonth       *string `json:"goal_creation_month"`
	GoalTarget              int64   `json:"goal_target"`
	GoalTargetMonth         *string `json:"goal_target_month"`
	GoalTargetDate          *string `json:"goal_target_date"`
	GoalPercentageComplete  *int    `json:"goal_percentage_complete"`
	GoalMonthsToBudget      *int    `json:"goal_months_to_budget"`
	GoalUnderFunded         *int64  `json:"goal_under_funded"`
	GoalOverallFunded       *int64  `json:"goal_overall_funded"`
	GoalOverallLeft         *int64  `json:"goal_overall_left"`
	GoalSnoozedAt           *string `json:"goal_snoozed_at"`
	Deleted                 bool    `json:"deleted"`
}

type wireCategory struct {
	wireCategoryBase
	BalanceFormatted           string   `json:"balance_formatted"`
	BalanceCurrency            float64  `json:"balance_currency"`
	ActivityFormatted          string   `json:"activity_formatted"`
	ActivityCurrency           float64  `json:"activity_currency"`
	BudgetedFormatted          string   `json:"budgeted_formatted"`
	BudgetedCurrency           float64  `json:"budgeted_currency"`
	GoalTargetFormatted        *string  `json:"goal_target_formatted"`
	GoalTargetCurrency         *float64 `json:"goal_target_currency"`
	GoalUnderFundedFormatted   *string  `json:"goal_under_funded_formatted"`
	GoalUnderFundedCurrency    *float64 `json:"goal_under_funded_currency"`
	GoalOverallFundedFormatted *string  `json:"goal_overall_funded_formatted"`
	GoalOverallFundedCurrency  *float64 `json:"goal_overall_funded_currency"`
	GoalOverallLeftFormatted   *string  `json:"goal_overall_left_formatted"`
	GoalOverallLeftCurrency    *float64 `json:"goal_overall_left_currency"`
}

type wirePayee struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	TransferAccountID *string `json:"transfer_account_id"`
	Deleted           bool    `json:"deleted"`
	Hidden            bool    `json:"hidden"`
	Categorization    string  `json:"categorization"`
	DefaultCategoryID *string `json:"default_category_id"`
}

// wireTransactionSummaryBase is the spec's TransactionSummaryBase, which
// the plan export uses; wireTransactionSummary adds the formatted
// companions that every other transaction shape carries.
type wireTransactionSummaryBase struct {
	ID                      string  `json:"id"`
	Date                    string  `json:"date"`
	Amount                  int64   `json:"amount"`
	Memo                    *string `json:"memo"`
	Cleared                 string  `json:"cleared"`
	Approved                bool    `json:"approved"`
	FlagColor               *string `json:"flag_color"`
	FlagName                *string `json:"flag_name"`
	AccountID               string  `json:"account_id"`
	PayeeID                 *string `json:"payee_id"`
	CategoryID              *string `json:"category_id"`
	TransferAccountID       *string `json:"transfer_account_id"`
	TransferTransactionID   *string `json:"transfer_transaction_id"`
	MatchedTransactionID    *string `json:"matched_transaction_id"`
	ImportID                *string `json:"import_id"`
	ImportPayeeName         *string `json:"import_payee_name"`
	ImportPayeeNameOriginal *string `json:"import_payee_name_original"`
	DebtTransactionType     *string `json:"debt_transaction_type"`
	Deleted                 bool    `json:"deleted"`
}

type wireTransactionSummary struct {
	wireTransactionSummaryBase
	AmountFormatted string  `json:"amount_formatted"`
	AmountCurrency  float64 `json:"amount_currency"`
}

type wireTransaction struct {
	wireTransactionSummary
	AccountName     string               `json:"account_name"`
	PayeeName       *string              `json:"payee_name"`
	CategoryName    *string              `json:"category_name"`
	Subtransactions []wireSubtransaction `json:"subtransactions"`
}

type wireHybridTransaction struct {
	wireTransactionSummary
	Type                string  `json:"type"`
	ParentTransactionID *string `json:"parent_transaction_id"`
	AccountName         string  `json:"account_name"`
	PayeeName           *string `json:"payee_name"`
	CategoryName        *string `json:"category_name"`
}

type wireSubtransactionBase struct {
	ID                    string  `json:"id"`
	TransactionID         string  `json:"transaction_id"`
	Amount                int64   `json:"amount"`
	Memo                  *string `json:"memo"`
	PayeeID               *string `json:"payee_id"`
	PayeeName             *string `json:"payee_name"`
	CategoryID            *string `json:"category_id"`
	CategoryName          *string `json:"category_name"`
	TransferAccountID     *string `json:"transfer_account_id"`
	TransferTransactionID *string `json:"transfer_transaction_id"`
	Deleted               bool    `json:"deleted"`
}

type wireSubtransaction struct {
	wireSubtransactionBase
	AmountFormatted string  `json:"amount_formatted"`
	AmountCurrency  float64 `json:"amount_currency"`
}

type wireScheduled struct {
	ID                string             `json:"id"`
	DateFirst         string             `json:"date_first"`
	DateNext          string             `json:"date_next"`
	Frequency         string             `json:"frequency"`
	Amount            int64              `json:"amount"`
	Memo              *string            `json:"memo"`
	FlagColor         *string            `json:"flag_color"`
	FlagName          *string            `json:"flag_name"`
	AccountID         string             `json:"account_id"`
	PayeeID           *string            `json:"payee_id"`
	CategoryID        *string            `json:"category_id"`
	TransferAccountID *string            `json:"transfer_account_id"`
	Deleted           bool               `json:"deleted"`
	AmountFormatted   string             `json:"amount_formatted"`
	AmountCurrency    float64            `json:"amount_currency"`
	AccountName       string             `json:"account_name"`
	PayeeName         *string            `json:"payee_name"`
	CategoryName      *string            `json:"category_name"`
	Subtransactions   []wireScheduledSub `json:"subtransactions"`
}

type wireScheduledSub struct {
	ID                     string  `json:"id"`
	ScheduledTransactionID string  `json:"scheduled_transaction_id"`
	Amount                 int64   `json:"amount"`
	Memo                   *string `json:"memo"`
	PayeeID                *string `json:"payee_id"`
	PayeeName              *string `json:"payee_name"`
	CategoryID             *string `json:"category_id"`
	CategoryName           *string `json:"category_name"`
	TransferAccountID      *string `json:"transfer_account_id"`
	Deleted                bool    `json:"deleted"`
	AmountFormatted        string  `json:"amount_formatted"`
	AmountCurrency         float64 `json:"amount_currency"`
}

type wireMonthSummaryBase struct {
	Month        string  `json:"month"`
	Note         *string `json:"note"`
	Income       int64   `json:"income"`
	Budgeted     int64   `json:"budgeted"`
	Activity     int64   `json:"activity"`
	ToBeBudgeted int64   `json:"to_be_budgeted"`
	AgeOfMoney   *int    `json:"age_of_money"`
	Deleted      bool    `json:"deleted"`
}

type wireMonthSummary struct {
	wireMonthSummaryBase
	IncomeFormatted       string  `json:"income_formatted"`
	IncomeCurrency        float64 `json:"income_currency"`
	BudgetedFormatted     string  `json:"budgeted_formatted"`
	BudgetedCurrency      float64 `json:"budgeted_currency"`
	ActivityFormatted     string  `json:"activity_formatted"`
	ActivityCurrency      float64 `json:"activity_currency"`
	ToBeBudgetedFormatted string  `json:"to_be_budgeted_formatted"`
	ToBeBudgetedCurrency  float64 `json:"to_be_budgeted_currency"`
}

type wireMonthDetailBase struct {
	wireMonthSummaryBase
	Categories []wireCategoryBase `json:"categories"`
}

type wireMonthDetail struct {
	wireMonthSummary
	Categories []wireCategory `json:"categories"`
}

type wireMoneyMovement struct {
	ID                   string  `json:"id"`
	Month                *string `json:"month"`
	MovedAt              *string `json:"moved_at"`
	Note                 *string `json:"note"`
	MoneyMovementGroupID *string `json:"money_movement_group_id"`
	PerformedByUserID    *string `json:"performed_by_user_id"`
	FromCategoryID       *string `json:"from_category_id"`
	ToCategoryID         *string `json:"to_category_id"`
	Amount               int64   `json:"amount"`
	AmountFormatted      string  `json:"amount_formatted"`
	AmountCurrency       float64 `json:"amount_currency"`
}

type wireMoneyMovementGroup struct {
	ID                string  `json:"id"`
	GroupCreatedAt    string  `json:"group_created_at"`
	Month             string  `json:"month"`
	Note              *string `json:"note"`
	PerformedByUserID *string `json:"performed_by_user_id"`
}

// view renders one plan against one ledger computation.
type view struct {
	l   *ledger
	now time.Time
	p   *plan
}

func newView(p *plan, now time.Time) *view {
	return &view{l: computeLedger(p, monthOfTime(now.UTC())), now: now, p: p}
}

func timestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func optionalTimestamp(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return ptr(timestamp(*t))
}

func (v *view) money(amount int64) (string, float64) {
	return formatMoney(amount, v.p.currency), float64(amount) / 1000
}

func (v *view) optionalMoney(amount *int64) (*string, *float64) {
	if amount == nil {
		return nil, nil
	}
	text, value := v.money(*amount)
	return &text, &value
}

func (v *view) planSummary(includeModified bool) wirePlanSummary {
	s := wirePlanSummary{
		ID:         v.p.id,
		Name:       v.p.name,
		FirstMonth: v.p.firstMonth.String(),
		LastMonth:  v.p.lastMonth.String(),
	}
	if includeModified {
		s.LastModifiedOn = timestamp(v.p.lastModified)
	}
	if v.p.dateFormat != nil {
		s.DateFormat = &wireDateFormat{Format: *v.p.dateFormat}
	}
	if c := v.p.currency; c != nil {
		s.CurrencyFormat = &wireCurrencyFormat{
			ISOCode: c.isoCode, ExampleFormat: c.exampleFormat, DecimalDigits: c.decimalDigits,
			DecimalSeparator: c.decimalSeparator, SymbolFirst: c.symbolFirst, GroupSeparator: c.groupSeparator,
			CurrencySymbol: c.currencySymbol, DisplaySymbol: c.displaySymbol,
		}
	}
	return s
}

func (v *view) account(a *account) wireAccount {
	b := v.l.accounts[a.id]
	w := wireAccount{
		ID: a.id, Name: a.name, Type: a.typ, OnBudget: a.onBudget, Closed: a.closed, Note: a.note,
		Balance: b.balance, ClearedBalance: b.cleared, UnclearedBalance: b.uncleared,
		TransferPayeeID: ptr(a.transferPayeeID), DirectImportLinked: a.directImportLinked,
		DirectImportInError: a.directImportInError, LastReconciledAt: optionalTimestamp(a.lastReconciledAt),
		DebtInterestRates: map[string]int{}, DebtMinimumPayments: map[string]int{}, DebtEscrowAmounts: map[string]int{},
		Deleted: a.deleted,
	}
	w.BalanceFormatted, w.BalanceCurrency = v.money(b.balance)
	w.ClearedBalanceFormatted, w.ClearedBalanceCurrency = v.money(b.cleared)
	w.UnclearedBalanceFormatted, w.UnclearedBalanceCurrency = v.money(b.uncleared)
	return w
}

func (v *view) accounts() []wireAccount {
	out := []wireAccount{}
	for _, a := range v.p.accounts {
		out = append(out, v.account(a))
	}
	return out
}

func (v *view) categoryBase(c *category, g *group, m month) wireCategoryBase {
	x := v.l.cells[m][c.id]
	w := wireCategoryBase{
		ID: c.id, CategoryGroupID: g.id, CategoryGroupName: g.name, Name: c.name,
		Hidden: c.hidden, Internal: c.internal, Note: c.note,
		Budgeted: x.budgeted, Activity: x.activity, Balance: x.available, Deleted: c.deleted,
	}
	if t := c.target; t != nil {
		state := evaluateGoal(t, m, x)
		w.GoalType = ptr(t.typ)
		w.GoalNeedsWholeAmount = t.needsWhole
		w.GoalDay = t.day
		w.GoalCadence = t.cadence
		w.GoalCadenceFrequency = t.cadenceFreq
		w.GoalCreationMonth = ptr(t.creationMonth.String())
		w.GoalTarget = t.amount
		w.GoalTargetDate = t.date
		w.GoalPercentageComplete = ptr(state.percentComplete)
		w.GoalMonthsToBudget = state.monthsToBudget
		w.GoalUnderFunded = ptr(state.underfunded)
		w.GoalOverallFunded = ptr(state.overallFunded)
		w.GoalOverallLeft = ptr(state.overallLeft)
		w.GoalSnoozedAt = optionalTimestamp(t.snoozedAt)
	}
	return w
}

func (v *view) category(c *category, g *group, m month) wireCategory {
	w := wireCategory{wireCategoryBase: v.categoryBase(c, g, m)}
	w.BalanceFormatted, w.BalanceCurrency = v.money(w.Balance)
	w.ActivityFormatted, w.ActivityCurrency = v.money(w.Activity)
	w.BudgetedFormatted, w.BudgetedCurrency = v.money(w.Budgeted)
	w.GoalTargetFormatted, w.GoalTargetCurrency = v.optionalMoney(&w.GoalTarget)
	w.GoalUnderFundedFormatted, w.GoalUnderFundedCurrency = v.optionalMoney(w.GoalUnderFunded)
	w.GoalOverallFundedFormatted, w.GoalOverallFundedCurrency = v.optionalMoney(w.GoalOverallFunded)
	w.GoalOverallLeftFormatted, w.GoalOverallLeftCurrency = v.optionalMoney(w.GoalOverallLeft)
	return w
}

func (v *view) currentMonth() month {
	return clampMonth(monthOfTime(v.now.UTC()), v.p)
}

// clampMonth maps the calendar month onto the plan's months so a plan
// whose range ends before "now" still answers the current-month views.
func clampMonth(m month, p *plan) month {
	return min(max(m, p.firstMonth), p.lastMonth)
}

// categoryGroups lists the groups with their current-month categories.
// With changed set, it is a delta: deleted entities are included, and
// only changed categories and groups holding a change are listed.
func (v *view) categoryGroups(changed func(key string) bool) []wireCategoryGroupWithCategories {
	delta := changed != nil
	m := v.currentMonth()
	out := []wireCategoryGroupWithCategories{}
	for _, g := range v.p.groups {
		if g.deleted && !delta {
			continue
		}
		w := wireCategoryGroupWithCategories{ID: g.id, Name: g.name, Hidden: g.hidden, Internal: g.internal, Deleted: g.deleted, Categories: []wireCategory{}}
		for _, c := range g.categories {
			if (delta && changed(categoryKey(c.id))) || (!delta && !c.deleted) {
				w.Categories = append(w.Categories, v.category(c, g, m))
			}
		}
		if delta && len(w.Categories) == 0 && !changed(groupKey(g.id)) {
			continue
		}
		out = append(out, w)
	}
	return out
}

func (v *view) group(g *group) wireCategoryGroup {
	return wireCategoryGroup{ID: g.id, Name: g.name, Hidden: g.hidden, Internal: g.internal, Deleted: g.deleted}
}

func (v *view) payee(py *payee) wirePayee {
	return wirePayee{
		ID: py.id, Name: py.name, TransferAccountID: py.transferAccountID, Deleted: py.deleted, Hidden: py.hidden,
		Categorization: py.categorization, DefaultCategoryID: py.defaultCategoryID,
	}
}

func (v *view) payeeName(id *string) *string {
	if id == nil {
		return nil
	}
	for _, py := range v.p.payees {
		if py.id == *id {
			return ptr(py.name)
		}
	}
	return nil
}

func (v *view) categoryName(id *string) *string {
	if id == nil {
		return nil
	}
	for _, g := range v.p.groups {
		for _, c := range g.categories {
			if c.id == *id {
				return ptr(c.name)
			}
		}
	}
	return nil
}

func (v *view) accountName(id string) string {
	for _, a := range v.p.accounts {
		if a.id == id {
			return a.name
		}
	}
	return ""
}

func (v *view) flagName(color *string) *string {
	if color == nil {
		return nil
	}
	if name, ok := v.p.flagNames[*color]; ok {
		return ptr(name)
	}
	return nil
}

func (v *view) transactionSummaryBase(tx *transaction) wireTransactionSummaryBase {
	return wireTransactionSummaryBase{
		ID: tx.id, Date: tx.date, Amount: tx.amount, Memo: tx.memo, Cleared: tx.cleared, Approved: tx.approved,
		FlagColor: tx.flagColor, FlagName: v.flagName(tx.flagColor), AccountID: tx.accountID, PayeeID: tx.payeeID,
		CategoryID: tx.categoryID, TransferAccountID: tx.transferAccountID, TransferTransactionID: tx.transferTransactionID,
		ImportID: tx.importID, ImportPayeeName: tx.importPayeeName, ImportPayeeNameOriginal: tx.importPayeeNameOriginal,
		Deleted: tx.deleted,
	}
}

func (v *view) transactionSummary(tx *transaction) wireTransactionSummary {
	w := wireTransactionSummary{wireTransactionSummaryBase: v.transactionSummaryBase(tx)}
	w.AmountFormatted, w.AmountCurrency = v.money(tx.amount)
	return w
}

func (v *view) transaction(tx *transaction) wireTransaction {
	w := wireTransaction{
		wireTransactionSummary: v.transactionSummary(tx),
		AccountName:            v.accountName(tx.accountID),
		PayeeName:              v.payeeName(tx.payeeID),
		CategoryName:           v.categoryName(tx.categoryID),
		Subtransactions:        []wireSubtransaction{},
	}
	if len(tx.subs) > 0 {
		w.CategoryName = ptr(splitCategoryName)
	}
	for _, sub := range tx.subs {
		w.Subtransactions = append(w.Subtransactions, v.subtransaction(tx, sub))
	}
	return w
}

func (v *view) subtransactionBase(tx *transaction, sub *subtransaction) wireSubtransactionBase {
	return wireSubtransactionBase{
		ID: sub.id, TransactionID: tx.id, Amount: sub.amount, Memo: sub.memo, PayeeID: sub.payeeID,
		PayeeName: v.payeeName(sub.payeeID), CategoryID: sub.categoryID, CategoryName: v.categoryName(sub.categoryID),
		Deleted: sub.deleted || tx.deleted,
	}
}

func (v *view) subtransaction(tx *transaction, sub *subtransaction) wireSubtransaction {
	w := wireSubtransaction{wireSubtransactionBase: v.subtransactionBase(tx, sub)}
	w.AmountFormatted, w.AmountCurrency = v.money(sub.amount)
	return w
}

// hybrids lists the transactions and split lines matching the
// predicates, in register order, as the category and payee transaction
// endpoints do.
func (v *view) hybrids(list []*transaction, matchTx func(*transaction) bool, matchSub func(*subtransaction) bool) []wireHybridTransaction {
	out := []wireHybridTransaction{}
	for _, tx := range list {
		if matchTx(tx) {
			out = append(out, wireHybridTransaction{
				wireTransactionSummary: v.transactionSummary(tx), Type: "transaction",
				AccountName: v.accountName(tx.accountID), PayeeName: v.payeeName(tx.payeeID),
				CategoryName: v.hybridCategoryName(tx),
			})
		}
		for _, sub := range tx.subs {
			if sub.deleted || !matchSub(sub) {
				continue
			}
			base := v.transactionSummary(tx)
			base.ID, base.Amount, base.Memo = sub.id, sub.amount, sub.memo
			base.PayeeID, base.CategoryID = sub.payeeID, sub.categoryID
			base.TransferAccountID, base.TransferTransactionID = nil, nil
			base.AmountFormatted, base.AmountCurrency = v.money(sub.amount)
			payeeName := v.payeeName(sub.payeeID)
			if payeeName == nil {
				payeeName = v.payeeName(tx.payeeID)
			}
			out = append(out, wireHybridTransaction{
				wireTransactionSummary: base, Type: "subtransaction", ParentTransactionID: ptr(tx.id),
				AccountName: v.accountName(tx.accountID), PayeeName: payeeName, CategoryName: v.categoryName(sub.categoryID),
			})
		}
	}
	return out
}

func (v *view) hybridCategoryName(tx *transaction) *string {
	if len(tx.subs) > 0 {
		return ptr(splitCategoryName)
	}
	return v.categoryName(tx.categoryID)
}

func (v *view) scheduled(st *scheduled) wireScheduled {
	w := wireScheduled{
		ID: st.id, DateFirst: st.dateFirst, DateNext: st.dateNext, Frequency: st.frequency, Amount: st.amount,
		Memo: st.memo, FlagColor: st.flagColor, FlagName: v.flagName(st.flagColor), AccountID: st.accountID,
		PayeeID: st.payeeID, CategoryID: st.categoryID, Deleted: st.deleted,
		AccountName: v.accountName(st.accountID), PayeeName: v.payeeName(st.payeeID), CategoryName: v.categoryName(st.categoryID),
		Subtransactions: []wireScheduledSub{},
	}
	if py := v.p.payee(derefOr(st.payeeID, "")); py != nil {
		w.TransferAccountID = py.transferAccountID
	}
	w.AmountFormatted, w.AmountCurrency = v.money(st.amount)
	if len(st.subs) > 0 {
		w.CategoryName = ptr(splitCategoryName)
	}
	for _, sub := range st.subs {
		w.Subtransactions = append(w.Subtransactions, v.scheduledSub(st, sub))
	}
	return w
}

func (v *view) scheduledSub(st *scheduled, sub *scheduledSub) wireScheduledSub {
	w := wireScheduledSub{
		ID: sub.id, ScheduledTransactionID: st.id, Amount: sub.amount, Memo: sub.memo, PayeeID: sub.payeeID,
		PayeeName: v.payeeName(sub.payeeID), CategoryID: sub.categoryID, CategoryName: v.categoryName(sub.categoryID),
		Deleted: sub.deleted || st.deleted,
	}
	w.AmountFormatted, w.AmountCurrency = v.money(sub.amount)
	return w
}

func (v *view) monthSummaryBase(m month) wireMonthSummaryBase {
	t := v.l.months[m]
	w := wireMonthSummaryBase{
		Month: m.String(), Income: t.income, Budgeted: t.budgeted, Activity: t.activity, ToBeBudgeted: t.readyToAssign,
	}
	if note, ok := v.p.monthNotes[m]; ok {
		w.Note = ptr(note)
	}
	if age, ok := v.p.monthAge[m]; ok {
		w.AgeOfMoney = ptr(age)
	}
	return w
}

func (v *view) monthSummary(m month) wireMonthSummary {
	w := wireMonthSummary{wireMonthSummaryBase: v.monthSummaryBase(m)}
	w.IncomeFormatted, w.IncomeCurrency = v.money(w.Income)
	w.BudgetedFormatted, w.BudgetedCurrency = v.money(w.Budgeted)
	w.ActivityFormatted, w.ActivityCurrency = v.money(w.Activity)
	w.ToBeBudgetedFormatted, w.ToBeBudgetedCurrency = v.money(w.ToBeBudgeted)
	return w
}

func (v *view) monthDetail(m month) wireMonthDetail {
	w := wireMonthDetail{wireMonthSummary: v.monthSummary(m), Categories: []wireCategory{}}
	for _, g := range v.p.groups {
		for _, c := range g.categories {
			if !c.deleted {
				w.Categories = append(w.Categories, v.category(c, g, m))
			}
		}
	}
	return w
}

func (v *view) monthDetailBase(m month) wireMonthDetailBase {
	w := wireMonthDetailBase{wireMonthSummaryBase: v.monthSummaryBase(m), Categories: []wireCategoryBase{}}
	for _, g := range v.p.groups {
		for _, c := range g.categories {
			if !c.deleted {
				w.Categories = append(w.Categories, v.categoryBase(c, g, m))
			}
		}
	}
	return w
}

func (v *view) moneyMovement(mm *moneyMovement) wireMoneyMovement {
	w := wireMoneyMovement{
		ID: mm.id, MovedAt: optionalTimestamp(mm.movedAt), Note: mm.note, MoneyMovementGroupID: mm.groupID,
		PerformedByUserID: mm.userID, FromCategoryID: mm.from, ToCategoryID: mm.to, Amount: mm.amount,
	}
	if mm.month != nil {
		w.Month = ptr(mm.month.String())
	}
	w.AmountFormatted, w.AmountCurrency = v.money(mm.amount)
	return w
}

func (v *view) moneyMovementGroup(g *moneyMovementGroup) wireMoneyMovementGroup {
	return wireMoneyMovementGroup{
		ID: g.id, GroupCreatedAt: timestamp(g.createdAt), Month: g.month.String(), Note: g.note, PerformedByUserID: g.userID,
	}
}

func derefOr(s *string, fallback string) string {
	if s == nil {
		return fallback
	}
	return *s
}

// formatMoney renders milliunits in a plan's currency format, such as
// "-$1,234.56" or "1.234,56€". A plan without a format gets two
// decimals and no symbol.
func formatMoney(amount int64, format *currencyFormat) string {
	digits, decimalSep, groupSep, symbol, symbolFirst := 2, ".", ",", "", true
	if format != nil {
		digits, decimalSep, groupSep, symbolFirst = format.decimalDigits, format.decimalSeparator, format.groupSeparator, format.symbolFirst
		if format.displaySymbol {
			symbol = format.currencySymbol
		}
	}
	negative := amount < 0
	magnitude := uint64(amount)
	if negative {
		magnitude = -magnitude
	}
	divisor := uint64(1)
	for range 3 - digits {
		divisor *= 10
	}
	scaled := (magnitude + divisor/2) / divisor
	scale := uint64(1)
	for range digits {
		scale *= 10
	}
	whole := strconv.FormatUint(scaled/scale, 10)
	var grouped strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			grouped.WriteString(groupSep)
		}
		grouped.WriteRune(r)
	}
	text := grouped.String()
	if digits > 0 {
		fraction := strconv.FormatUint(scaled%scale, 10)
		text += decimalSep + strings.Repeat("0", digits-len(fraction)) + fraction
	}
	if symbolFirst {
		text = symbol + text
	} else {
		text += symbol
	}
	if negative {
		text = "-" + text
	}
	return text
}
