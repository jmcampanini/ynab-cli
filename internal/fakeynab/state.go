package fakeynab

// stateDocument is the canonical dump GET /_fake/state returns, indented
// so line diffs of two dumps are readable. It holds
// every live entity in the API's own shapes and fixed order, and leaves
// out what varies between runs that reach the same state: server
// knowledge, last_modified_on, and deleted entities.
type stateDocument struct {
	Now   string      `json:"now"`
	User  string      `json:"user_id"`
	Plans []statePlan `json:"plans"`
}

type statePlan struct {
	wirePlanSummary
	Accounts              []wireAccount            `json:"accounts"`
	CategoryGroups        []wireCategoryGroup      `json:"category_groups"`
	Months                []wireMonthDetail        `json:"months"`
	Payees                []wirePayee              `json:"payees"`
	Transactions          []wireTransaction        `json:"transactions"`
	ScheduledTransactions []wireScheduled          `json:"scheduled_transactions"`
	MoneyMovements        []wireMoneyMovement      `json:"money_movements"`
	MoneyMovementGroups   []wireMoneyMovementGroup `json:"money_movement_groups"`
}

func (s *Server) state() stateDocument {
	doc := stateDocument{Now: timestamp(s.st.now), User: s.st.userID, Plans: []statePlan{}}
	for _, p := range s.st.plans {
		v := newView(p, s.st.now)
		sp := statePlan{
			wirePlanSummary: v.planSummary(false),
			Accounts:        []wireAccount{}, CategoryGroups: []wireCategoryGroup{}, Months: []wireMonthDetail{},
			Payees: []wirePayee{}, Transactions: []wireTransaction{}, ScheduledTransactions: []wireScheduled{},
			MoneyMovements: []wireMoneyMovement{}, MoneyMovementGroups: []wireMoneyMovementGroup{},
		}
		for _, a := range p.accounts {
			if !a.deleted {
				sp.Accounts = append(sp.Accounts, v.account(a))
			}
		}
		for _, g := range p.groups {
			if !g.deleted {
				sp.CategoryGroups = append(sp.CategoryGroups, v.group(g))
			}
		}
		for _, m := range p.months() {
			sp.Months = append(sp.Months, v.monthDetail(m))
		}
		for _, py := range p.payees {
			if !py.deleted {
				sp.Payees = append(sp.Payees, v.payee(py))
			}
		}
		for _, tx := range sortedTransactions(p.liveTransactions()) {
			sp.Transactions = append(sp.Transactions, v.transaction(tx))
		}
		for _, st := range p.scheduled {
			if !st.deleted {
				sp.ScheduledTransactions = append(sp.ScheduledTransactions, v.scheduled(st))
			}
		}
		for _, mm := range p.movements {
			sp.MoneyMovements = append(sp.MoneyMovements, v.moneyMovement(mm))
		}
		for _, g := range p.movementGroups {
			sp.MoneyMovementGroups = append(sp.MoneyMovementGroups, v.moneyMovementGroup(g))
		}
		doc.Plans = append(doc.Plans, sp)
	}
	return doc
}
