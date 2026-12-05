package fakeynab

import (
	"strings"
)

func getUser(c *call) (response, *apiError) {
	return ok(func() any { return map[string]any{"user": map[string]string{"id": c.s.st.userID}} }), nil
}

func getPlans(c *call) (response, *apiError) {
	includeAccounts := c.query.Get("include_accounts") == "true"
	return ok(func() any {
		plans := []wirePlanSummary{}
		for _, p := range c.s.st.plans {
			v := newView(p, c.s.st.now)
			summary := v.planSummary(true)
			if includeAccounts {
				summary.Accounts = v.accounts()
			}
			plans = append(plans, summary)
		}
		return map[string]any{"plans": plans, "default_plan": nil}
	}), nil
}

func getPlan(c *call) (response, *apiError) {
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		return map[string]any{"plan": c.view().planDetail(changed), "server_knowledge": c.knowledge()}
	}), nil
}

// planDetail is the full plan export, or with changed set the entities
// that changed since a server knowledge.
func (v *view) planDetail(changed func(string) bool) wirePlanDetail {
	keep := func(key string, deleted bool) bool {
		if changed != nil {
			return changed(key)
		}
		return !deleted
	}
	d := wirePlanDetail{
		wirePlanSummary: v.planSummary(true),
		Accounts:        []wireAccount{}, Payees: []wirePayee{}, PayeeLocations: []struct{}{},
		CategoryGroups: []wireCategoryGroup{}, Categories: []wireCategoryBase{}, Months: []wireMonthDetailBase{},
		Transactions: []wireTransactionSummaryBase{}, Subtransactions: []wireSubtransactionBase{},
		ScheduledTransactions: []wireScheduled{}, ScheduledSubtransactions: []wireScheduledSub{},
	}
	for _, a := range v.p.accounts {
		if keep(accountKey(a.id), a.deleted) {
			d.Accounts = append(d.Accounts, v.account(a))
		}
	}
	for _, py := range v.p.payees {
		if keep(payeeKey(py.id), py.deleted) {
			d.Payees = append(d.Payees, v.payee(py))
		}
	}
	current := v.currentMonth()
	for _, g := range v.p.groups {
		if keep(groupKey(g.id), g.deleted) {
			d.CategoryGroups = append(d.CategoryGroups, v.group(g))
		}
		for _, c := range g.categories {
			if keep(categoryKey(c.id), c.deleted) {
				d.Categories = append(d.Categories, v.categoryBase(c, g, current))
			}
		}
	}
	for _, m := range v.p.months() {
		if keep(monthKey(v.p.id, m), false) {
			d.Months = append(d.Months, v.monthDetailBase(m))
		}
	}
	for _, tx := range sortedTransactions(v.p.transactions) {
		if !keep(transactionKey(tx.id), tx.deleted) {
			continue
		}
		d.Transactions = append(d.Transactions, v.transactionSummaryBase(tx))
		for _, sub := range tx.subs {
			d.Subtransactions = append(d.Subtransactions, v.subtransactionBase(tx, sub))
		}
	}
	for _, st := range v.p.scheduled {
		if !keep(scheduledKey(st.id), st.deleted) {
			continue
		}
		w := v.scheduled(st)
		d.ScheduledSubtransactions = append(d.ScheduledSubtransactions, w.Subtransactions...)
		w.Subtransactions = []wireScheduledSub{}
		d.ScheduledTransactions = append(d.ScheduledTransactions, w)
	}
	return d
}

func getPlanSettings(c *call) (response, *apiError) {
	return ok(func() any {
		summary := c.view().planSummary(false)
		return map[string]any{"settings": map[string]any{"date_format": summary.DateFormat, "currency_format": summary.CurrencyFormat}}
	}), nil
}

func getAccounts(c *call) (response, *apiError) {
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		v := c.view()
		accounts := []wireAccount{}
		for _, a := range c.plan.accounts {
			if (changed == nil && !a.deleted) || (changed != nil && changed(accountKey(a.id))) {
				accounts = append(accounts, v.account(a))
			}
		}
		return map[string]any{"accounts": accounts, "server_knowledge": c.knowledge()}
	}), nil
}

func (c *call) account() (*account, *apiError) {
	a := c.plan.account(c.params["account_id"])
	if a == nil {
		return nil, resourceNotFound("Account %s not found", c.params["account_id"])
	}
	return a, nil
}

func getAccount(c *call) (response, *apiError) {
	a, err := c.account()
	if err != nil {
		return response{}, err
	}
	return ok(func() any { return map[string]any{"account": c.view().account(a)} }), nil
}

var creatableAccountTypes = map[string]bool{
	"checking": true, "savings": true, "cash": true, "creditCard": true, "otherAsset": true, "otherLiability": true,
}

func createAccount(c *call) (response, *apiError) {
	var body struct {
		Account *struct {
			Balance opt[int64]  `json:"balance"`
			Name    opt[string] `json:"name"`
			Type    opt[string] `json:"type"`
		} `json:"account"`
	}
	if err := decodeBody(c.body, &body); err != nil {
		return response{}, err
	}
	in := body.Account
	switch {
	case in == nil:
		return response{}, badRequest("account is required")
	case !in.Name.has() || strings.TrimSpace(in.Name.v) == "":
		return response{}, badRequest("account.name is required")
	case !in.Type.has() || !creatableAccountTypes[in.Type.v]:
		return response{}, badRequest("account.type must be one of checking, savings, cash, creditCard, otherAsset, otherLiability")
	case !in.Balance.has():
		return response{}, badRequest("account.balance is required")
	}
	a := c.s.st.addAccount(c.plan, in.Name.v, in.Type.v, in.Balance.v, c.s.st.today())
	return created(func() any { return map[string]any{"account": c.fresh().account(a)} }), nil
}

func getCategories(c *call) (response, *apiError) {
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		return map[string]any{"category_groups": c.view().categoryGroups(changed), "server_knowledge": c.knowledge()}
	}), nil
}

func (c *call) category() (*category, *group, *apiError) {
	cat, g := c.plan.category(c.params["category_id"])
	if cat == nil {
		return nil, nil, resourceNotFound("Category %s not found", c.params["category_id"])
	}
	return cat, g, nil
}

func getCategory(c *call) (response, *apiError) {
	cat, g, err := c.category()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		v := c.view()
		return map[string]any{"category": v.category(cat, g, v.currentMonth())}
	}), nil
}

// month resolves the {month} path parameter, an ISO date or "current",
// to one of the plan's months.
func (c *call) month() (month, *apiError) {
	text := c.params["month"]
	var m month
	if text == "current" {
		m = c.s.st.currentMonth()
	} else {
		parsed, err := parseDate("month", text)
		if err != nil {
			return 0, err
		}
		m = monthOfTime(parsed)
	}
	if m < c.plan.firstMonth || m > c.plan.lastMonth {
		return 0, resourceNotFound("Month %s not found", m)
	}
	return m, nil
}

func getMonths(c *call) (response, *apiError) {
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		v := c.view()
		months := []wireMonthSummary{}
		for _, m := range c.plan.months() {
			if changed == nil || changed(monthKey(c.plan.id, m)) {
				months = append(months, v.monthSummary(m))
			}
		}
		return map[string]any{"months": months, "server_knowledge": c.knowledge()}
	}), nil
}

func getMonth(c *call) (response, *apiError) {
	m, err := c.month()
	if err != nil {
		return response{}, err
	}
	return ok(func() any { return map[string]any{"month": c.view().monthDetail(m)} }), nil
}

func getMonthCategory(c *call) (response, *apiError) {
	m, err := c.month()
	if err != nil {
		return response{}, err
	}
	cat, g, err := c.category()
	if err != nil {
		return response{}, err
	}
	return ok(func() any { return map[string]any{"category": c.view().category(cat, g, m)} }), nil
}

func updateMonthCategory(c *call) (response, *apiError) {
	m, err := c.month()
	if err != nil {
		return response{}, err
	}
	cat, g, err := c.category()
	if err != nil {
		return response{}, err
	}
	var body struct {
		Category *struct {
			Budgeted opt[int64] `json:"budgeted"`
		} `json:"category"`
	}
	if err := decodeBody(c.body, &body); err != nil {
		return response{}, err
	}
	if body.Category == nil || !body.Category.Budgeted.has() {
		return response{}, badRequest("category.budgeted is required")
	}
	if cat.internal {
		return response{}, badRequest("The assigned amount of %s cannot be changed", cat.name)
	}
	st := c.s.st
	previous := c.plan.budgeted[m][cat.id]
	c.plan.setBudgeted(m, cat.id, body.Category.Budgeted.v)
	if delta := body.Category.Budgeted.v - previous; delta != 0 {
		group := &moneyMovementGroup{id: st.newID(kindMoneyMovementGroup), createdAt: st.now, month: m, userID: ptr(st.userID)}
		c.plan.movementGroups = append(c.plan.movementGroups, group)
		st.recordAssignment(c.plan, m, cat, delta, nil, ptr(group.id))
	}
	return ok(func() any {
		return map[string]any{"category": c.fresh().category(cat, g, m), "server_knowledge": c.knowledge()}
	}), nil
}

func getMoneyMovements(c *call) (response, *apiError) {
	return c.moneyMovements(nil)
}

func getMonthMoneyMovements(c *call) (response, *apiError) {
	m, err := c.month()
	if err != nil {
		return response{}, err
	}
	return c.moneyMovements(&m)
}

func (c *call) moneyMovements(only *month) (response, *apiError) {
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		v := c.view()
		list := []wireMoneyMovement{}
		for _, mm := range c.plan.movements {
			if only != nil && (mm.month == nil || *mm.month != *only) {
				continue
			}
			if changed != nil && !changed(movementKey(mm.id)) {
				continue
			}
			list = append(list, v.moneyMovement(mm))
		}
		return map[string]any{"money_movements": list, "server_knowledge": c.knowledge()}
	}), nil
}

func getMoneyMovementGroups(c *call) (response, *apiError) {
	return c.moneyMovementGroups(nil)
}

func getMonthMoneyMovementGroups(c *call) (response, *apiError) {
	m, err := c.month()
	if err != nil {
		return response{}, err
	}
	return c.moneyMovementGroups(&m)
}

func (c *call) moneyMovementGroups(only *month) (response, *apiError) {
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		v := c.view()
		list := []wireMoneyMovementGroup{}
		for _, g := range c.plan.movementGroups {
			if (only != nil && g.month != *only) || (changed != nil && !changed(movementGroupKey(g.id))) {
				continue
			}
			list = append(list, v.moneyMovementGroup(g))
		}
		return map[string]any{"money_movement_groups": list, "server_knowledge": c.knowledge()}
	}), nil
}

func getPayees(c *call) (response, *apiError) {
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		v := c.view()
		payees := []wirePayee{}
		for _, py := range c.plan.payees {
			if (changed == nil && !py.deleted) || (changed != nil && changed(payeeKey(py.id))) {
				payees = append(payees, v.payee(py))
			}
		}
		return map[string]any{"payees": payees, "server_knowledge": c.knowledge()}
	}), nil
}

func (c *call) payee() (*payee, *apiError) {
	py := c.plan.payee(c.params["payee_id"])
	if py == nil {
		return nil, resourceNotFound("Payee %s not found", c.params["payee_id"])
	}
	return py, nil
}

func getPayee(c *call) (response, *apiError) {
	py, err := c.payee()
	if err != nil {
		return response{}, err
	}
	return ok(func() any { return map[string]any{"payee": c.view().payee(py)} }), nil
}

func getPayeeLocations(*call) (response, *apiError) {
	return ok(func() any { return map[string]any{"payee_locations": []struct{}{}} }), nil
}

// validPayeeName applies the API's rules for a payee's own name: present,
// at most 500 characters, not reserved, and unique ignoring case.
func validPayeeName(p *plan, name string, self *payee) *apiError {
	switch {
	case strings.TrimSpace(name) == "":
		return badRequest("payee.name is required")
	case len([]rune(name)) > 500:
		return badRequest("payee.name must be at most 500 characters")
	case reservedPayeeName(name):
		return badRequest("payee.name cannot start with %q, \"Starting Balance\", or a balance adjustment name", transferPayeePrefix)
	}
	if existing := p.payeeNamed(name); existing != nil && existing != self {
		return badRequest("A payee named %q already exists", existing.name)
	}
	return nil
}

func createPayee(c *call) (response, *apiError) {
	var body struct {
		Payee *struct {
			Name opt[string] `json:"name"`
		} `json:"payee"`
	}
	if err := decodeBody(c.body, &body); err != nil {
		return response{}, err
	}
	if body.Payee == nil {
		return response{}, badRequest("payee is required")
	}
	if err := validPayeeName(c.plan, body.Payee.Name.v, nil); err != nil {
		return response{}, err
	}
	py := c.s.st.addPayee(c.plan, body.Payee.Name.v)
	return created(func() any { return map[string]any{"payee": c.fresh().payee(py), "server_knowledge": c.knowledge()} }), nil
}

func updatePayee(c *call) (response, *apiError) {
	py, err := c.payee()
	if err != nil {
		return response{}, err
	}
	var body struct {
		Payee *struct {
			Categorization    opt[string] `json:"categorization"`
			DefaultCategoryID opt[string] `json:"default_category_id"`
			Hidden            opt[bool]   `json:"hidden"`
			Name              opt[string] `json:"name"`
		} `json:"payee"`
	}
	if err := decodeBody(c.body, &body); err != nil {
		return response{}, err
	}
	if body.Payee == nil {
		return response{}, badRequest("payee is required")
	}
	in := body.Payee
	if py.transferAccountID != nil && (in.Name.set || in.Hidden.set) {
		return response{}, badRequest("Transfer payees cannot be renamed or hidden")
	}
	if in.Name.set && (in.Name.null || in.Name.v != py.name) {
		if err := validPayeeName(c.plan, in.Name.v, py); err != nil {
			return response{}, err
		}
		py.name = in.Name.v
	}
	if in.Hidden.set {
		if in.Hidden.null {
			return response{}, badRequest("payee.hidden must be true or false")
		}
		py.hidden = in.Hidden.v
	}
	if err := c.categorizePayee(py, in.Categorization, in.DefaultCategoryID); err != nil {
		return response{}, err
	}
	return ok(func() any { return map[string]any{"payee": c.fresh().payee(py), "server_knowledge": c.knowledge()} }), nil
}

// categorizePayee applies categorization and default_category_id as the
// spec's SavePayee describes them: default_category_id is used only with
// fixed, is required for fixed unless the payee already has one, and must
// be ready to assign or a visible category that is not a credit card
// payment category. Leaving fixed clears it. Neither field changes how
// the fake categorizes new transactions.
func (c *call) categorizePayee(py *payee, categorization, defaultCategory opt[string]) *apiError {
	next := py.categorization
	if categorization.set {
		switch {
		case categorization.null:
			return badRequest("payee.categorization must be history, fixed, or none")
		case categorization.v != "history" && categorization.v != "fixed" && categorization.v != "none":
			return badRequest("payee.categorization must be history, fixed, or none, got %q", categorization.v)
		}
		next = categorization.v
	}
	chosen := py.defaultCategoryID
	if defaultCategory.set {
		if next != "fixed" {
			return badRequest("payee.default_category_id is only used when categorization is fixed")
		}
		chosen = nil
		if defaultCategory.has() {
			cat, g := c.plan.category(defaultCategory.v)
			switch {
			case cat == nil:
				return badRequest("payee.default_category_id %s does not exist", defaultCategory.v)
			case cat != c.plan.readyToAssign() && (cat.internal || cat.hidden || g.hidden || cat.creditCardAccountID != ""):
				return badRequest("payee.default_category_id must be ready to assign or a visible category that is not a credit card payment category")
			}
			chosen = ptr(cat.id)
		}
	}
	if next != "fixed" {
		chosen = nil
	} else if chosen == nil {
		return badRequest("payee.default_category_id is required when categorization is fixed")
	}
	py.categorization, py.defaultCategoryID = next, chosen
	return nil
}

func getScheduledTransactions(c *call) (response, *apiError) {
	changed, err := c.changedSince()
	if err != nil {
		return response{}, err
	}
	return ok(func() any {
		v := c.view()
		list := []wireScheduled{}
		for _, st := range c.plan.scheduled {
			if (changed == nil && !st.deleted) || (changed != nil && changed(scheduledKey(st.id))) {
				list = append(list, v.scheduled(st))
			}
		}
		return map[string]any{"scheduled_transactions": list, "server_knowledge": c.knowledge()}
	}), nil
}

func getScheduledTransaction(c *call) (response, *apiError) {
	id := c.params["scheduled_transaction_id"]
	for _, st := range c.plan.scheduled {
		if st.id == id && !st.deleted {
			return ok(func() any { return map[string]any{"scheduled_transaction": c.view().scheduled(st)} }), nil
		}
	}
	return response{}, resourceNotFound("Scheduled transaction %s not found", id)
}

func importTransactions(*call) (response, *apiError) {
	return ok(func() any { return map[string]any{"transaction_ids": []string{}} }), nil
}
