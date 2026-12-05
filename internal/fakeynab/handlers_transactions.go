package fakeynab

import (
	"slices"
	"time"
)

type saveTx struct {
	AccountID       opt[string]    `json:"account_id"`
	Amount          opt[int64]     `json:"amount"`
	Approved        opt[bool]      `json:"approved"`
	CategoryID      opt[string]    `json:"category_id"`
	Cleared         opt[string]    `json:"cleared"`
	Date            opt[string]    `json:"date"`
	FlagColor       opt[string]    `json:"flag_color"`
	ID              opt[string]    `json:"id"`
	ImportID        opt[string]    `json:"import_id"`
	Memo            opt[string]    `json:"memo"`
	PayeeID         opt[string]    `json:"payee_id"`
	PayeeName       opt[string]    `json:"payee_name"`
	Subtransactions opt[[]saveSub] `json:"subtransactions"`
}

type saveSub struct {
	Amount     opt[int64]  `json:"amount"`
	CategoryID opt[string] `json:"category_id"`
	Memo       opt[string] `json:"memo"`
	PayeeID    opt[string] `json:"payee_id"`
	PayeeName  opt[string] `json:"payee_name"`
}

// filter builds the listing predicate from since_date, until_date, and
// type. Without since_date the plan, account, category, and payee
// listings start one year before today, as the API documents.
func (c *call) filter(defaultSince bool) (func(*transaction) bool, *apiError) {
	since := c.query.Get("since_date")
	if since == "" && defaultSince {
		since = c.s.st.now.UTC().AddDate(-1, 0, 0).Format(time.DateOnly)
	}
	until := c.query.Get("until_date")
	for _, bound := range [][2]string{{"since_date", since}, {"until_date", until}} {
		if bound[1] != "" {
			if _, err := parseDate(bound[0], bound[1]); err != nil {
				return nil, err
			}
		}
	}
	kind := c.query.Get("type")
	if kind != "" && kind != "unapproved" && kind != "uncategorized" {
		return nil, badRequest("type must be uncategorized or unapproved")
	}
	return func(tx *transaction) bool {
		switch {
		case since != "" && tx.date < since:
			return false
		case until != "" && tx.date > until:
			return false
		case kind == "unapproved" && tx.approved:
			return false
		case kind == "uncategorized" && (tx.categoryID != nil || len(tx.subs) > 0):
			return false
		}
		return true
	}, nil
}

// listTransactions answers a register listing: live transactions that
// match, or with last_knowledge_of_server every changed one, deleted
// ones included.
func (c *call) listTransactions(defaultSince bool, scope func(*transaction) bool) (response, *apiError) {
	match, err := c.filter(defaultSince)
	if err != nil {
		return response{}, err
	}
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		v := c.view()
		list := []wireTransaction{}
		for _, tx := range sortedTransactions(c.plan.transactions) {
			if !scope(tx) || !match(tx) {
				continue
			}
			if (changed == nil && tx.deleted) || (changed != nil && !changed(transactionKey(tx.id))) {
				continue
			}
			list = append(list, v.transaction(tx))
		}
		return map[string]any{"transactions": list, "server_knowledge": c.knowledge()}
	}), nil
}

func getTransactions(c *call) (response, *apiError) {
	return c.listTransactions(true, func(*transaction) bool { return true })
}

func getAccountTransactions(c *call) (response, *apiError) {
	a, err := c.account()
	if err != nil {
		return response{}, err
	}
	return c.listTransactions(true, func(tx *transaction) bool { return tx.accountID == a.id })
}

func getMonthTransactions(c *call) (response, *apiError) {
	m, err := c.month()
	if err != nil {
		return response{}, err
	}
	return c.listTransactions(false, func(tx *transaction) bool { return monthOfDate(tx.date) == m })
}

func (c *call) listHybrids(matchTx func(*transaction) bool, matchSub func(*subtransaction) bool) (response, *apiError) {
	match, err := c.filter(true)
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		var list []*transaction
		for _, tx := range sortedTransactions(c.plan.liveTransactions()) {
			if match(tx) {
				list = append(list, tx)
			}
		}
		return map[string]any{"transactions": c.view().hybrids(list, matchTx, matchSub), "server_knowledge": c.knowledge()}
	}), nil
}

func getCategoryTransactions(c *call) (response, *apiError) {
	cat, _, err := c.category()
	if err != nil {
		return response{}, err
	}
	return c.listHybrids(
		func(tx *transaction) bool { return derefOr(tx.categoryID, "") == cat.id },
		func(sub *subtransaction) bool { return derefOr(sub.categoryID, "") == cat.id },
	)
}

func getPayeeTransactions(c *call) (response, *apiError) {
	py, err := c.payee()
	if err != nil {
		return response{}, err
	}
	return c.listHybrids(
		func(tx *transaction) bool { return derefOr(tx.payeeID, "") == py.id },
		func(sub *subtransaction) bool { return derefOr(sub.payeeID, "") == py.id },
	)
}

func (c *call) liveTransaction(id string) (*transaction, *apiError) {
	tx := c.plan.transaction(id)
	if tx == nil {
		return nil, resourceNotFound("Transaction %s not found", id)
	}
	return tx, nil
}

func getTransaction(c *call) (response, *apiError) {
	tx, err := c.liveTransaction(c.params["transaction_id"])
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		return map[string]any{"transaction": c.view().transaction(tx), "server_knowledge": c.knowledge()}
	}), nil
}

func deleteTransaction(c *call) (response, *apiError) {
	tx, err := c.liveTransaction(c.params["transaction_id"])
	if err != nil {
		return response{}, err
	}
	removeTransaction(c.plan, tx)
	return ok(func() any {
		return map[string]any{"transaction": c.fresh().transaction(tx), "server_knowledge": c.knowledge()}
	}), nil
}

func (c *call) checkDate(field, text string) *apiError {
	parsed, err := parseDate(field, text)
	if err != nil {
		return err
	}
	if text > c.s.st.today() {
		return badRequest("%s must not be in the future; use a scheduled transaction", field)
	}
	if monthOfTime(parsed) < c.plan.firstMonth {
		return badRequest("%s is before the plan's first month %s", field, c.plan.firstMonth)
	}
	return nil
}

// resolvePayee resolves payee_id, or payee_name when payee_id is absent
// or null: an existing payee with that name, ignoring case, or a new one.
func (c *call) resolvePayee(id, name opt[string]) (*payee, *apiError) {
	if id.has() {
		py := c.plan.payee(id.v)
		if py == nil {
			return nil, badRequest("payee_id %s does not exist", id.v)
		}
		return py, nil
	}
	if !name.has() || name.v == "" {
		return nil, nil
	}
	if err := checkLength("payee_name", &name.v, 200); err != nil {
		return nil, err
	}
	if py := c.plan.payeeNamed(name.v); py != nil {
		return py, nil
	}
	return c.s.st.addPayee(c.plan, name.v), nil
}

func (c *call) resolveCategory(id opt[string]) (*category, *apiError) {
	if !id.has() {
		return nil, nil
	}
	cat, _ := c.plan.category(id.v)
	if cat == nil {
		return nil, badRequest("category_id %s does not exist", id.v)
	}
	return cat, nil
}

func (c *call) resolveSubs(lines []saveSub) ([]subInput, *apiError) {
	var subs []subInput
	for _, line := range lines {
		if !line.Amount.set {
			return nil, badRequest("Every subtransaction requires an amount")
		}
		if err := checkLength("memo", line.Memo.pointer(), 500); err != nil {
			return nil, err
		}
		py, err := c.resolvePayee(line.PayeeID, line.PayeeName)
		if err != nil {
			return nil, err
		}
		cat, err := c.resolveCategory(line.CategoryID)
		if err != nil {
			return nil, err
		}
		subs = append(subs, subInput{amount: line.Amount.v, category: cat, memo: nonEmpty(line.Memo), payee: py})
	}
	return subs, nil
}

func (c *call) newTransaction(in saveTx) (txInput, *apiError) {
	if !in.AccountID.has() {
		return txInput{}, badRequest("account_id is required")
	}
	a := c.plan.account(in.AccountID.v)
	if a == nil {
		return txInput{}, badRequest("account_id %s does not exist", in.AccountID.v)
	}
	if !in.Date.has() {
		return txInput{}, badRequest("date is required")
	}
	if err := c.checkDate("date", in.Date.v); err != nil {
		return txInput{}, err
	}
	if !in.Amount.set {
		return txInput{}, badRequest("amount is required")
	}
	if err := checkLength("memo", in.Memo.pointer(), 500); err != nil {
		return txInput{}, err
	}
	if err := checkLength("import_id", in.ImportID.pointer(), 36); err != nil {
		return txInput{}, err
	}
	cleared, err := clearedValue(in.Cleared, clearedUncleared)
	if err != nil {
		return txInput{}, err
	}
	flag, err := flagValue(in.FlagColor)
	if err != nil {
		return txInput{}, err
	}
	py, err := c.resolvePayee(in.PayeeID, in.PayeeName)
	if err != nil {
		return txInput{}, err
	}
	cat, err := c.resolveCategory(in.CategoryID)
	if err != nil {
		return txInput{}, err
	}
	subs, err := c.resolveSubs(in.Subtransactions.v)
	if err != nil {
		return txInput{}, err
	}
	return txInput{
		account: a, date: in.Date.v, amount: in.Amount.v, payee: py, category: cat, memo: nonEmpty(in.Memo),
		cleared: cleared, approved: in.Approved.has() && in.Approved.v, flag: flag, importID: nonEmpty(in.ImportID),
		subs: subs,
	}, nil
}

func (c *call) duplicateImport(accountID string, importID *string) bool {
	if importID == nil {
		return false
	}
	for _, tx := range c.plan.liveTransactions() {
		if tx.accountID == accountID && derefOr(tx.importID, "") == *importID {
			return true
		}
	}
	return false
}

func createTransactions(c *call) (response, *apiError) {
	var body struct {
		Transaction  *saveTx  `json:"transaction"`
		Transactions []saveTx `json:"transactions"`
	}
	if err := decodeBody(c.body, &body); err != nil {
		return response{}, err
	}
	if body.Transaction == nil && body.Transactions == nil {
		return response{}, badRequest("Provide transaction or transactions")
	}

	if body.Transaction != nil {
		in, err := c.newTransaction(*body.Transaction)
		if err != nil {
			return response{}, err
		}
		if c.duplicateImport(in.account.id, in.importID) {
			return response{}, conflict("A transaction on this account already has import_id %s", *in.importID)
		}
		tx, err := c.s.st.insertTransaction(c.plan, in)
		if err != nil {
			return response{}, err
		}
		return created(func() any {
			return map[string]any{"transaction_ids": []string{tx.id}, "transaction": c.fresh().transaction(tx), "server_knowledge": c.knowledge()}
		}), nil
	}

	var saved []*transaction
	duplicates := []string{}
	for _, entry := range body.Transactions {
		in, err := c.newTransaction(entry)
		if err != nil {
			return response{}, err
		}
		if c.duplicateImport(in.account.id, in.importID) {
			duplicates = append(duplicates, *in.importID)
			continue
		}
		tx, err := c.s.st.insertTransaction(c.plan, in)
		if err != nil {
			return response{}, err
		}
		saved = append(saved, tx)
	}
	return created(func() any {
		v := c.fresh()
		ids, list := []string{}, []wireTransaction{}
		for _, tx := range saved {
			ids = append(ids, tx.id)
			list = append(list, v.transaction(tx))
		}
		return map[string]any{"transaction_ids": ids, "transactions": list, "duplicate_import_ids": duplicates, "server_knowledge": c.knowledge()}
	}), nil
}

// applyUpdate changes the fields an update names. A split keeps its
// date, amount, category, and lines, as the API documents.
func (c *call) applyUpdate(tx *transaction, in saveTx) *apiError {
	split := len(tx.subs) > 0
	if in.AccountID.has() && in.AccountID.v != tx.accountID {
		if c.plan.account(in.AccountID.v) == nil {
			return badRequest("account_id %s does not exist", in.AccountID.v)
		}
		tx.accountID = in.AccountID.v
	}
	if in.Date.has() && !split {
		if err := c.checkDate("date", in.Date.v); err != nil {
			return err
		}
		tx.date = in.Date.v
	}
	if in.Amount.has() && !split {
		tx.amount = in.Amount.v
	}
	if in.PayeeID.set || in.PayeeName.set {
		py, err := c.resolvePayee(in.PayeeID, in.PayeeName)
		if err != nil {
			return err
		}
		tx.payeeID = nil
		if py != nil {
			tx.payeeID = ptr(py.id)
		}
	}
	if in.CategoryID.set && !split {
		cat, err := c.resolveCategory(in.CategoryID)
		if err != nil {
			return err
		}
		tx.categoryID = nil
		if cat != nil {
			tx.categoryID = ptr(cat.id)
		}
	}
	if in.Memo.set {
		if err := checkLength("memo", in.Memo.pointer(), 500); err != nil {
			return err
		}
		tx.memo = nonEmpty(in.Memo)
	}
	if in.Cleared.set {
		cleared, err := clearedValue(in.Cleared, tx.cleared)
		if err != nil {
			return err
		}
		tx.cleared = cleared
	}
	if in.Approved.has() {
		tx.approved = in.Approved.v
	}
	if in.FlagColor.set {
		flag, err := flagValue(in.FlagColor)
		if err != nil {
			return err
		}
		tx.flagColor = flag
	}
	if len(in.Subtransactions.v) > 0 {
		if split {
			return badRequest("The lines of an existing split cannot be changed")
		}
		subs, err := c.resolveSubs(in.Subtransactions.v)
		if err != nil {
			return err
		}
		if err := c.s.st.setSubtransactions(tx, subs); err != nil {
			return err
		}
	}
	return c.s.st.settle(c.plan, tx)
}

func updateTransactions(c *call) (response, *apiError) {
	var body struct {
		Transactions []saveTx `json:"transactions"`
	}
	if err := decodeBody(c.body, &body); err != nil {
		return response{}, err
	}
	if body.Transactions == nil {
		return response{}, badRequest("transactions is required")
	}
	var saved []*transaction
	for _, entry := range body.Transactions {
		tx, err := c.updateTarget(entry)
		if err != nil {
			return response{}, err
		}
		if err := c.applyUpdate(tx, entry); err != nil {
			return response{}, err
		}
		if !slices.Contains(saved, tx) {
			saved = append(saved, tx)
		}
	}
	return ok(func() any {
		v := c.fresh()
		ids, list := []string{}, []wireTransaction{}
		for _, tx := range saved {
			ids = append(ids, tx.id)
			list = append(list, v.transaction(tx))
		}
		return map[string]any{"transaction_ids": ids, "transactions": list, "server_knowledge": c.knowledge()}
	}), nil
}

// updateTarget finds the transaction a bulk update entry names, by id
// or, when id is absent or null, by import_id.
func (c *call) updateTarget(entry saveTx) (*transaction, *apiError) {
	if entry.ID.has() {
		tx := c.plan.transaction(entry.ID.v)
		if tx == nil {
			return nil, badRequest("Transaction %s not found", entry.ID.v)
		}
		return tx, nil
	}
	if entry.ImportID.has() {
		for _, tx := range c.plan.liveTransactions() {
			if derefOr(tx.importID, "") == entry.ImportID.v {
				return tx, nil
			}
		}
		return nil, badRequest("No transaction has import_id %s", entry.ImportID.v)
	}
	return nil, badRequest("Each transaction requires an id or import_id")
}

func replaceTransaction(c *call) (response, *apiError) {
	tx, err := c.liveTransaction(c.params["transaction_id"])
	if err != nil {
		return response{}, err
	}
	var body struct {
		Transaction *saveTx `json:"transaction"`
	}
	if err := decodeBody(c.body, &body); err != nil {
		return response{}, err
	}
	if body.Transaction == nil {
		return response{}, badRequest("transaction is required")
	}
	if err := c.applyUpdate(tx, *body.Transaction); err != nil {
		return response{}, err
	}
	return ok(func() any {
		return map[string]any{"transaction": c.fresh().transaction(tx), "server_knowledge": c.knowledge()}
	}), nil
}
