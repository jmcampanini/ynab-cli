package fakeynab

import (
	"time"
)

// ledger holds every value derived from the register and the assigned
// amounts. It is recomputed from scratch for each request, so a write
// cannot leave a stale total behind.
type ledger struct {
	accounts map[string]balances
	cells    map[month]map[string]cell
	months   map[month]monthTotals
}

type balances struct {
	balance   int64
	cleared   int64
	uncleared int64
}

type cell struct {
	activity  int64
	available int64
	budgeted  int64
	carryover int64
}

type monthTotals struct {
	activity      int64
	budgeted      int64
	income        int64
	readyToAssign int64
}

func computeLedger(p *plan) *ledger {
	l := &ledger{
		accounts: map[string]balances{},
		cells:    map[month]map[string]cell{},
		months:   map[month]monthTotals{},
	}
	onBudget := map[string]bool{}
	for _, a := range p.accounts {
		onBudget[a.id] = a.onBudget
	}
	rta := p.readyToAssign()

	activity := map[month]map[string]int64{}
	income := map[month]int64{}
	uncategorized := map[month]int64{}
	charge := func(m month, categoryID *string, amount int64) {
		switch {
		case categoryID == nil:
			uncategorized[m] += amount
		case rta != nil && *categoryID == rta.id:
			income[m] += amount
		default:
			if activity[m] == nil {
				activity[m] = map[string]int64{}
			}
			activity[m][*categoryID] += amount
		}
	}

	for _, tx := range p.liveTransactions() {
		b := l.accounts[tx.accountID]
		b.balance += tx.amount
		if tx.cleared == clearedUncleared {
			b.uncleared += tx.amount
		} else {
			b.cleared += tx.amount
		}
		l.accounts[tx.accountID] = b

		if !onBudget[tx.accountID] {
			continue
		}
		if tx.transferAccountID != nil && onBudget[*tx.transferAccountID] {
			continue
		}
		m := monthOfDate(tx.date)
		if len(tx.subs) == 0 {
			charge(m, tx.categoryID, tx.amount)
			continue
		}
		for _, sub := range tx.subs {
			if !sub.deleted {
				charge(m, sub.categoryID, sub.amount)
			}
		}
	}

	previous := map[string]int64{}
	var readyToAssign, overspentBefore int64
	for _, m := range p.months() {
		cells := map[string]cell{}
		var totals monthTotals
		var overspent int64
		for _, g := range p.groups {
			for _, c := range g.categories {
				if rta != nil && c.id == rta.id {
					cells[c.id] = cell{}
					continue
				}
				carry := max(0, previous[c.id])
				x := cell{
					activity:  activity[m][c.id],
					budgeted:  p.budgeted[m][c.id],
					carryover: carry,
				}
				x.available = carry + x.budgeted + x.activity
				overspent += max(0, -x.available)
				previous[c.id] = x.available
				cells[c.id] = x
				totals.activity += x.activity
				totals.budgeted += x.budgeted
			}
		}
		totals.activity += uncategorized[m]
		totals.income = income[m]
		readyToAssign += income[m] + uncategorized[m] - totals.budgeted - overspentBefore
		totals.readyToAssign = readyToAssign
		overspentBefore = overspent
		l.cells[m] = cells
		l.months[m] = totals
	}
	return l
}

// goal is a target's state in one month, in the API's goal_* terms.
type goal struct {
	monthsToBudget  *int
	overallFunded   int64
	overallLeft     int64
	percentComplete int
	underfunded     int64
}

// evaluateGoal computes what a target needs in month m from the
// category's amounts that month. Funding counts the carryover for
// balance and refill targets and only the month's assignment for
// monthly funding, set-aside, and debt targets. A target snoozed in m
// asks for nothing that month.
func evaluateGoal(t *target, m month, x cell) goal {
	needed := t.amount
	monthsLeft := 1
	funded := x.budgeted
	switch t.typ {
	case "TB":
		funded = x.carryover + x.budgeted
	case "TBD":
		funded = x.carryover + x.budgeted
		monthsLeft = monthsUntil(m, t.date)
		needed = ceilDiv(max(0, t.amount-x.carryover), int64(monthsLeft)) + x.carryover
	case "NEED":
		if t.needsWhole == nil || !*t.needsWhole {
			funded = x.carryover + x.budgeted
		}
		switch cadenceOf(t) {
		case 2:
			day := 0
			if t.day != nil {
				day = *t.day
			}
			needed = t.amount * int64(weekdaysIn(m, time.Weekday(day)))
		case 13:
			monthsLeft = monthsUntil(m, t.date)
			needed = ceilDiv(max(0, t.amount-x.carryover), int64(monthsLeft)) + x.carryover
		}
	}
	g := goal{overallFunded: max(0, funded)}
	g.underfunded = max(0, needed-g.overallFunded)
	if t.snoozedAt != nil && monthOfTime(t.snoozedAt.UTC()) == m {
		g.underfunded = 0
	}
	whole := t.amount
	if t.typ == "NEED" && cadenceOf(t) == 2 {
		whole = needed
	}
	g.overallLeft = max(0, whole-g.overallFunded)
	if whole > 0 {
		g.percentComplete = int(min(100, g.overallFunded*100/whole))
	} else {
		g.percentComplete = 100
	}
	if t.typ != "TB" {
		g.monthsToBudget = ptr(monthsLeft)
	}
	return g
}

func cadenceOf(t *target) int {
	if t.cadence == nil {
		return 0
	}
	return *t.cadence
}

// monthsUntil counts the months from m through the month of date,
// inclusive, and at least one once the date has passed.
func monthsUntil(m month, date *string) int {
	if date == nil {
		return 1
	}
	return max(1, int(monthOfDate(*date)-m)+1)
}

func weekdaysIn(m month, day time.Weekday) int {
	count := 0
	for d := 1; d <= m.days(); d++ {
		if time.Date(m.year(), m.calendar(), d, 0, 0, 0, 0, time.UTC).Weekday() == day {
			count++
		}
	}
	return count
}

func ceilDiv(a, b int64) int64 {
	return (a + b - 1) / b
}
