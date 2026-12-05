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

// computeLedger derives every amount from the register and the assigned
// amounts. current is the plan month of "now": its ready to assign, and
// that of every later month, is reduced by what is already assigned in
// the months after it.
func computeLedger(p *plan, current month) *ledger {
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
	var assignedLater int64
	for m := p.lastMonth; m >= p.firstMonth; m-- {
		if m >= current {
			totals := l.months[m]
			totals.readyToAssign -= assignedLater
			l.months[m] = totals
		}
		assignedLater += l.months[m].budgeted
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
// category's amounts that month.
//
//   - Monthly funding and debt targets need the target from the month's
//     assignment.
//   - Monthly and weekly NEED targets need the target, or the target once
//     per goal_day weekday in the month, from the month's assignment when
//     goal_needs_whole_amount is true (set aside) and from carryover plus
//     assignment when it is false (refill).
//   - Balance targets need the target from carryover plus assignment.
//   - By-date balance targets and yearly NEED targets accumulate: they
//     need the carryover plus an even share of what is left over the
//     months through the target date, from carryover plus assignment.
//
// Underfunded is what is needed less what is funded, so a negative
// assignment raises it; overall funded is floored at zero. A target
// snoozed in m asks for nothing that month.
func evaluateGoal(t *target, m month, x cell) goal {
	accumulated := x.carryover + x.budgeted
	monthsLeft := 1
	needed, funded := t.amount, x.budgeted
	setAside := t.needsWhole != nil && *t.needsWhole
	switch {
	case t.typ == "TB":
		funded = accumulated
	case t.typ == "TBD" || (t.typ == "NEED" && cadenceOf(t) == 13):
		monthsLeft = monthsUntil(m, t.date)
		needed = x.carryover + ceilDiv(max(0, t.amount-x.carryover), int64(monthsLeft))
		funded = accumulated
	case t.typ == "NEED":
		if cadenceOf(t) == 2 {
			day := 0
			if t.day != nil {
				day = *t.day
			}
			needed = t.amount * int64(weekdaysIn(m, time.Weekday(day)))
		}
		if !setAside {
			funded = accumulated
		}
	}
	whole := t.amount
	if t.typ == "NEED" && cadenceOf(t) == 2 {
		whole = needed
	}
	g := goal{overallFunded: max(0, funded), underfunded: max(0, needed-funded)}
	if t.snoozedAt != nil && monthOfTime(t.snoozedAt.UTC()) == m {
		g.underfunded = 0
	}
	g.overallLeft = max(0, whole-g.overallFunded)
	g.percentComplete = 100
	if whole > 0 {
		g.percentComplete = int(min(100, g.overallFunded*100/whole))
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
