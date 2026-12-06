package fakeynab

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

// seed builds the starting state around now: the "Household" plan and
// the smaller "Side Business" plan. Generation is deterministic: the
// same now always yields the same state, IDs included.
func seed(now time.Time) *store {
	st := &store{now: now.UTC()}
	st.userID = st.newID(kindUser)
	st.plans = []*plan{seedHousehold(st), seedSideBusiness(st)}
	return st
}

// seeder lays out one plan relative to the current month. Past months
// are complete; the current month only has entries up to today.
type seeder struct {
	accounts   map[string]*account
	categories map[string]*category
	cur        month
	p          *plan
	rng        *rand.Rand
	st         *store
	today      int
}

func newSeeder(st *store, name string, currency *currencyFormat, dateFormat string, first, last month, seed uint64) *seeder {
	p := &plan{
		id: st.newID(kindPlan), name: name, currency: currency, dateFormat: ptr(dateFormat),
		firstMonth: first, lastMonth: last, lastModified: st.now.Add(-2 * time.Hour),
		budgeted: map[month]map[string]int64{}, monthNotes: map[month]string{}, monthAge: map[month]int{},
		flagNames: map[string]string{},
	}
	b := &seeder{
		accounts: map[string]*account{}, categories: map[string]*category{}, cur: st.currentMonth(),
		p: p, rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), st: st, today: st.now.Day(),
	}
	master := b.group(masterGroupName, false)
	master.internal = true
	b.categories[readyToAssignName] = &category{id: st.newID(kindCategory), name: readyToAssignName, internal: true}
	master.categories = append(master.categories, b.categories[readyToAssignName])
	b.group(creditCardGroupName, false).internal = true
	b.payee(startingBalanceName)
	b.payee("Manual Balance Adjustment")
	b.payee("Reconciliation Balance Adjustment")
	return b
}

func (b *seeder) group(name string, hidden bool) *group {
	g := &group{id: b.st.newID(kindGroup), name: name, hidden: hidden}
	b.p.groups = append(b.p.groups, g)
	return g
}

func (b *seeder) category(g *group, name string, t *target) *category {
	c := &category{id: b.st.newID(kindCategory), name: name, target: t, hidden: g.hidden}
	g.categories = append(g.categories, c)
	b.categories[name] = c
	return c
}

func (b *seeder) payee(name string) *payee {
	if py := b.p.payeeNamed(name); py != nil {
		return py
	}
	return b.st.addPayee(b.p, name)
}

func (b *seeder) account(name, typ string, balance int64) *account {
	a := b.st.addAccount(b.p, name, typ, balance, b.p.firstMonth.date(1))
	b.accounts[name] = a
	if typ == "creditCard" {
		cards := b.p.creditCardGroup().categories
		b.categories[creditCardGroupName+": "+name] = cards[len(cards)-1]
	}
	return a
}

// entry is one seeded register line. Category "" leaves it
// uncategorized; transferTo makes it a transfer; split replaces the
// category and the amount with lines.
type entry struct {
	account    string
	amount     int64
	category   string
	cleared    string
	day        int
	flag       string
	imported   string
	memo       string
	month      month
	payee      string
	split      []line
	transferTo string
	unapproved bool
}

type line struct {
	amount   int64
	category string
	memo     string
}

// add records an entry unless its day is still ahead in the current
// month. Cleared state defaults by age: reconciled two or more months
// back on accounts that reconcile, cleared until three days ago, then
// uncleared.
func (b *seeder) add(e entry) *transaction {
	day := min(e.day, e.month.days())
	if e.month == b.cur && day > b.today {
		return nil
	}
	date := e.month.date(day)
	if len(e.split) > 0 {
		e.amount = 0
		for _, l := range e.split {
			e.amount += l.amount
		}
	}
	in := txInput{account: b.accounts[e.account], date: date, amount: e.amount, approved: !e.unapproved, cleared: e.cleared}
	if in.cleared == "" {
		in.cleared = b.clearedFor(in.account, e.month, day)
	}
	if e.transferTo != "" {
		in.payee = b.p.payee(b.accounts[e.transferTo].transferPayeeID)
	} else if e.payee != "" {
		in.payee = b.payee(e.payee)
	}
	if e.category != "" {
		in.category = b.categories[e.category]
	}
	if e.memo != "" {
		in.memo = ptr(e.memo)
	}
	if e.flag != "" {
		in.flag = ptr(e.flag)
	}
	if e.imported != "" {
		in.importID = ptr(fmt.Sprintf("YNAB:%d:%s:1", e.amount, date))
		in.importPayeeName = ptr(strings.ToUpper(e.payee))
		in.importPayeeNameOriginal = ptr(e.imported)
	}
	for _, l := range e.split {
		sub := subInput{amount: l.amount, category: b.categories[l.category]}
		if l.memo != "" {
			sub.memo = ptr(l.memo)
		}
		in.subs = append(in.subs, sub)
	}
	tx, err := b.st.insertTransaction(b.p, in)
	if err != nil {
		panic("seed entry rejected: " + err.Error())
	}
	if other := b.p.transaction(derefOr(tx.transferTransactionID, "")); other != nil {
		other.cleared = b.clearedFor(b.p.account(other.accountID), e.month, day)
	}
	return tx
}

func (b *seeder) clearedFor(a *account, m month, day int) string {
	switch {
	case m <= b.cur-2 && a.lastReconciledAt != nil:
		return clearedReconciled
	case m < b.cur || day <= b.today-3:
		return clearedCleared
	}
	return clearedUncleared
}

// spread returns n days spread across a month, fewer in the current
// month in proportion to the days that have passed.
func (b *seeder) spread(m month, n int) []int {
	last := m.days()
	if m == b.cur {
		last = b.today
		n = max(1, n*b.today/m.days())
	}
	days := make([]int, n)
	for i := range days {
		days[i] = 1 + (i*last)/n + b.rng.IntN(max(1, last/n))
		days[i] = min(days[i], last)
	}
	return days
}

// amount is a random outflow between lo and hi currency units, in whole
// cents.
func (b *seeder) amount(lo, hi int) int64 {
	cents := lo*100 + b.rng.IntN((hi-lo)*100+1)
	return -int64(cents) * 10
}

func units(dollars float64) int64 {
	return int64(dollars*1000 + 0.5*sign(dollars))
}

func sign(x float64) float64 {
	if x < 0 {
		return -1
	}
	return 1
}

// assign sets the month's assigned amounts and records them as one
// group of money movements from ready to assign, as the plan's history.
func (b *seeder) assign(m month, amounts map[string]float64, order []string) {
	at := m.first().Add(9 * time.Hour)
	if at.After(b.st.now) {
		at = b.st.now
	}
	g := &moneyMovementGroup{id: b.st.newID(kindMoneyMovementGroup), createdAt: at, month: m, userID: ptr(b.st.userID)}
	b.p.movementGroups = append(b.p.movementGroups, g)
	for _, name := range order {
		amount, ok := amounts[name]
		if !ok || amount == 0 {
			continue
		}
		c := b.categories[name]
		b.p.setBudgeted(m, c.id, b.p.budgeted[m][c.id]+units(amount))
		mm := &moneyMovement{
			id: b.st.newID(kindMoneyMovement), amount: units(amount), month: ptr(m), movedAt: ptr(at),
			groupID: ptr(g.id), userID: ptr(b.st.userID), to: ptr(c.id),
		}
		b.p.movements = append(b.p.movements, mm)
	}
}

// move shifts assigned money between two categories in one month and
// records the movement.
func (b *seeder) move(m month, day int, from, to string, amount float64, note string) {
	at := m.first().Add(time.Duration(day-1)*24*time.Hour + 20*time.Hour)
	if at.After(b.st.now) {
		at = b.st.now
	}
	src, dst := b.categories[from], b.categories[to]
	b.p.setBudgeted(m, src.id, b.p.budgeted[m][src.id]-units(amount))
	b.p.setBudgeted(m, dst.id, b.p.budgeted[m][dst.id]+units(amount))
	g := &moneyMovementGroup{id: b.st.newID(kindMoneyMovementGroup), createdAt: at, month: m, note: ptr(note), userID: ptr(b.st.userID)}
	b.p.movementGroups = append(b.p.movementGroups, g)
	b.p.movements = append(b.p.movements, &moneyMovement{
		id: b.st.newID(kindMoneyMovement), amount: units(amount), month: ptr(m), movedAt: ptr(at), note: ptr(note),
		groupID: ptr(g.id), userID: ptr(b.st.userID), from: ptr(src.id), to: ptr(dst.id),
	})
}

// nextMonthly is the next date on or after tomorrow that falls on day.
func (b *seeder) nextMonthly(day int) string {
	if day > b.today {
		return b.cur.date(min(day, b.cur.days()))
	}
	next := b.cur + 1
	return next.date(min(day, next.days()))
}

func (b *seeder) schedule(account, payee string, amount float64, category, frequency, first, next, memo, flag string, split []line) {
	st := &scheduled{
		id: b.st.newID(kindScheduled), accountID: b.accounts[account].id, amount: units(amount),
		dateFirst: first, dateNext: next, frequency: frequency,
	}
	if name, isTransfer := strings.CutPrefix(payee, transferPayeePrefix); isTransfer {
		st.payeeID = ptr(b.accounts[name].transferPayeeID)
	} else {
		st.payeeID = ptr(b.payee(payee).id)
	}
	if category != "" {
		st.categoryID = ptr(b.categories[category].id)
	}
	if memo != "" {
		st.memo = ptr(memo)
	}
	if flag != "" {
		st.flagColor = ptr(flag)
	}
	for _, l := range split {
		sub := &scheduledSub{id: b.st.newID(kindScheduledSub), amount: l.amount, categoryID: ptr(b.categories[l.category].id)}
		if l.memo != "" {
			sub.memo = ptr(l.memo)
		}
		st.subs = append(st.subs, sub)
	}
	b.p.scheduled = append(b.p.scheduled, st)
}

func (b *seeder) balanceOn(accountName, date string) int64 {
	var total int64
	for _, tx := range b.p.liveTransactions() {
		if tx.accountID == b.accounts[accountName].id && tx.date <= date {
			total += tx.amount
		}
	}
	return total
}
