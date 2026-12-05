package fakeynab

import (
	"encoding/json"
)

func accountKey(id string) string       { return "account:" + id }
func categoryKey(id string) string      { return "category:" + id }
func groupKey(id string) string         { return "group:" + id }
func payeeKey(id string) string         { return "payee:" + id }
func transactionKey(id string) string   { return "transaction:" + id }
func scheduledKey(id string) string     { return "scheduled:" + id }
func movementKey(id string) string      { return "movement:" + id }
func movementGroupKey(id string) string { return "movement_group:" + id }
func monthKey(planID string, m month) string {
	return "month:" + planID + ":" + m.String()
}

// refreshVersions re-renders every entity and stamps the ones whose
// rendering changed with the current server knowledge. Derived values
// count, so a transaction write also marks the account, categories, and
// months whose amounts it moved, as delta requests expect. Transactions
// and scheduled transactions are compared on their own fields only, so
// renaming an account, payee, or category does not mark them.
func (s *Server) refreshVersions() {
	stamp := func(key string, value any) {
		rendered, _ := json.Marshal(value)
		if previous, ok := s.versions[key]; ok && previous.rendered == string(rendered) {
			return
		}
		s.versions[key] = version{knowledge: s.knowledge, rendered: string(rendered)}
	}
	for _, p := range s.st.plans {
		v := newView(p, s.st.now)
		current := v.currentMonth()
		for _, a := range p.accounts {
			stamp(accountKey(a.id), v.account(a))
		}
		for _, g := range p.groups {
			stamp(groupKey(g.id), v.group(g))
			for _, c := range g.categories {
				stamp(categoryKey(c.id), v.category(c, g, current))
			}
		}
		for _, py := range p.payees {
			stamp(payeeKey(py.id), v.payee(py))
		}
		for _, tx := range p.transactions {
			stamp(transactionKey(tx.id), ownTransactionFields(v, tx))
		}
		for _, st := range p.scheduled {
			stamp(scheduledKey(st.id), ownScheduledFields(v, st))
		}
		for _, m := range p.months() {
			stamp(monthKey(p.id, m), v.monthSummary(m))
		}
		for _, mm := range p.movements {
			stamp(movementKey(mm.id), v.moneyMovement(mm))
		}
		for _, g := range p.movementGroups {
			stamp(movementGroupKey(g.id), v.moneyMovementGroup(g))
		}
	}
}

func ownTransactionFields(v *view, tx *transaction) any {
	lines := []wireSubtransactionBase{}
	for _, sub := range tx.subs {
		line := v.subtransactionBase(tx, sub)
		line.PayeeName, line.CategoryName = nil, nil
		lines = append(lines, line)
	}
	return []any{v.transactionSummaryBase(tx), lines}
}

func ownScheduledFields(v *view, st *scheduled) any {
	w := v.scheduled(st)
	w.AccountName, w.PayeeName, w.CategoryName = "", nil, nil
	for i := range w.Subtransactions {
		w.Subtransactions[i].PayeeName, w.Subtransactions[i].CategoryName = nil, nil
	}
	return w
}
