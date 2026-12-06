package fakeynab

import (
	"slices"
	"strings"
)

// onBudgetTypes are the account types the API creates on the plan;
// the others are tracking accounts.
var onBudgetTypes = map[string]bool{"checking": true, "savings": true, "cash": true, "creditCard": true}

// addAccount creates an account the way the API does: with its transfer
// payee, a starting balance entry dated on the given day, and, for a
// credit card, a payment category.
func (st *store) addAccount(p *plan, name, typ string, balance int64, date string) *account {
	a := &account{id: st.newID(kindAccount), name: name, typ: typ, onBudget: onBudgetTypes[typ]}
	transferPayee := &payee{id: st.newID(kindPayee), name: transferPayeePrefix + name, transferAccountID: ptr(a.id), categorization: "none"}
	a.transferPayeeID = transferPayee.id
	p.accounts = append(p.accounts, a)
	p.payees = append(p.payees, transferPayee)
	if typ == "creditCard" {
		if g := p.creditCardGroup(); g != nil {
			g.categories = append(g.categories, &category{id: st.newID(kindCategory), name: name, creditCardAccountID: a.id})
		}
	}

	starting := p.payeeNamed(startingBalanceName)
	if starting == nil {
		starting = st.addPayee(p, startingBalanceName)
	}
	in := txInput{account: a, date: date, amount: balance, payee: starting, cleared: clearedCleared, approved: true}
	if a.onBudget {
		in.category = p.readyToAssign()
	}
	_, _ = st.insertTransaction(p, in)
	return a
}

func (st *store) addPayee(p *plan, name string) *payee {
	py := &payee{id: st.newID(kindPayee), name: name, categorization: "history"}
	p.payees = append(p.payees, py)
	return py
}

type txInput struct {
	account                 *account
	amount                  int64
	approved                bool
	category                *category
	cleared                 string
	date                    string
	flag                    *string
	importID                *string
	importPayeeName         *string
	importPayeeNameOriginal *string
	memo                    *string
	payee                   *payee
	subs                    []subInput
}

type subInput struct {
	amount   int64
	category *category
	memo     *string
	payee    *payee
}

// insertTransaction records a new transaction, and for a transfer its
// other side, after the caller has validated every reference.
func (st *store) insertTransaction(p *plan, in txInput) (*transaction, *apiError) {
	tx := &transaction{
		id: st.newID(kindTransaction), accountID: in.account.id, date: in.date, amount: in.amount,
		approved: in.approved, cleared: in.cleared, flagColor: in.flag, memo: in.memo, importID: in.importID,
		importPayeeName: in.importPayeeName, importPayeeNameOriginal: in.importPayeeNameOriginal,
	}
	tx.seq = st.counters[kindTransaction]
	if in.payee != nil {
		tx.payeeID = ptr(in.payee.id)
	}
	if in.category != nil {
		tx.categoryID = ptr(in.category.id)
	}
	if err := st.setSubtransactions(tx, in.subs); err != nil {
		return nil, err
	}
	p.transactions = append(p.transactions, tx)
	if err := st.settle(p, tx); err != nil {
		return nil, err
	}
	return tx, nil
}

func (st *store) setSubtransactions(tx *transaction, lines []subInput) *apiError {
	if len(lines) == 0 {
		return nil
	}
	var total int64
	for _, line := range lines {
		if line.payee != nil && line.payee.transferAccountID != nil {
			return badRequest("fakeynab does not support transfers on split lines")
		}
		total += line.amount
	}
	if total != tx.amount {
		return badRequest("The sum of subtransaction amounts (%d) must equal the transaction amount (%d)", total, tx.amount)
	}
	tx.categoryID = nil
	for _, line := range lines {
		sub := &subtransaction{id: st.newID(kindSubtransaction), amount: line.amount, memo: line.memo}
		if line.payee != nil {
			sub.payeeID = ptr(line.payee.id)
		}
		if line.category != nil && line.category.creditCardAccountID == "" {
			sub.categoryID = ptr(line.category.id)
		}
		tx.subs = append(tx.subs, sub)
	}
	return nil
}

// settle enforces the rules that tie a transaction to its account and
// payee after any change: tracking accounts and transfers between plan
// accounts carry no category, credit card payment categories are
// ignored, splits are refused where the API refuses them, and a
// transfer payee keeps exactly one matching entry on the other account.
func (st *store) settle(p *plan, tx *transaction) *apiError {
	source := p.account(tx.accountID)
	if tx.categoryID != nil {
		if c, _ := p.category(*tx.categoryID); c == nil || c.creditCardAccountID != "" {
			tx.categoryID = nil
		}
	}
	if !source.onBudget {
		tx.categoryID = nil
		if len(tx.subs) > 0 {
			return badRequest("Splits are not allowed on tracking accounts")
		}
	}

	var target *account
	if tx.payeeID != nil {
		if py := p.payee(*tx.payeeID); py != nil && py.transferAccountID != nil {
			target = p.account(*py.transferAccountID)
		}
	}
	other := p.transaction(derefOr(tx.transferTransactionID, ""))
	if other != nil && (target == nil || other.accountID != target.id) {
		other.deleted = true
		other = nil
	}
	if target == nil {
		tx.transferAccountID, tx.transferTransactionID = nil, nil
		return nil
	}
	if target.id == source.id {
		return badRequest("A transfer cannot go to the account it comes from")
	}
	bothOnBudget := source.onBudget && target.onBudget
	if bothOnBudget && len(tx.subs) > 0 {
		return badRequest("Splits are not allowed on transfers between plan accounts")
	}
	if other == nil {
		other = &transaction{id: st.newID(kindTransaction), accountID: target.id, cleared: clearedUncleared, approved: tx.approved}
		other.seq = st.counters[kindTransaction]
		p.transactions = append(p.transactions, other)
	}
	other.amount, other.date, other.memo = -tx.amount, tx.date, clonePtr(tx.memo)
	other.payeeID = ptr(source.transferPayeeID)
	other.transferAccountID, other.transferTransactionID = ptr(source.id), ptr(tx.id)
	tx.transferAccountID, tx.transferTransactionID = ptr(target.id), ptr(other.id)
	if bothOnBudget {
		tx.categoryID = nil
		other.categoryID = nil
	}
	if !target.onBudget {
		other.categoryID = nil
	}
	return nil
}

// removeTransaction deletes a transaction, its lines, and the other side
// of a transfer.
func removeTransaction(p *plan, tx *transaction) {
	tx.deleted = true
	for _, sub := range tx.subs {
		sub.deleted = true
	}
	if other := p.transaction(derefOr(tx.transferTransactionID, "")); other != nil {
		other.deleted = true
	}
}

// recordAssignment records the money movement the API logs when an
// assigned amount changes: from ready to assign to the category for an
// increase, and back for a decrease.
func (st *store) recordAssignment(p *plan, m month, c *category, delta int64, note *string, groupID *string) {
	if delta == 0 {
		return
	}
	mm := &moneyMovement{
		id: st.newID(kindMoneyMovement), amount: max(delta, -delta), month: ptr(m), movedAt: ptr(st.now),
		note: note, groupID: groupID, userID: ptr(st.userID),
	}
	if delta > 0 {
		mm.to = ptr(c.id)
	} else {
		mm.from = ptr(c.id)
	}
	p.movements = append(p.movements, mm)
}

func reservedPayeeName(name string) bool {
	for _, prefix := range []string{transferPayeePrefix, startingBalanceName, "Manual Balance Adjustment", "Reconciliation Balance Adjustment"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func removeCategory(g *group, c *category) {
	g.categories = slices.DeleteFunc(g.categories, func(x *category) bool { return x == c })
}
