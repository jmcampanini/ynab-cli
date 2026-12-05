package fakeynab

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type kind int

const (
	kindPlan kind = iota + 1
	kindAccount
	kindGroup
	kindCategory
	kindPayee
	kindTransaction
	kindSubtransaction
	kindScheduled
	kindScheduledSub
	kindMoneyMovement
	kindMoneyMovementGroup
	kindUser
	kindCount
)

// store is the whole mutable state of one fake. Every field is plain
// data so clone can copy it before a write and restore it on failure.
type store struct {
	counters [kindCount]int64
	now      time.Time
	plans    []*plan
	userID   string
}

// newID returns the next ID of a kind. IDs are UUID-shaped so clients
// that validate the spec's uuid format accept them, and the kind is
// visible in the first group, as in 00000006-0000-4000-8000-00000000002a.
func (s *store) newID(k kind) string {
	s.counters[k]++
	return fmt.Sprintf("%08x-0000-4000-8000-%012x", int(k), s.counters[k])
}

func (s *store) today() string {
	return s.now.UTC().Format(time.DateOnly)
}

func (s *store) currentMonth() month {
	return monthOfTime(s.now.UTC())
}

func (s *store) planByRef(ref string) *plan {
	if ref == "last-used" || ref == "default" {
		return s.plans[0]
	}
	for _, p := range s.plans {
		if p.id == ref {
			return p
		}
	}
	return nil
}

type currencyFormat struct {
	currencySymbol   string
	decimalDigits    int
	decimalSeparator string
	displaySymbol    bool
	exampleFormat    string
	groupSeparator   string
	isoCode          string
	symbolFirst      bool
}

type plan struct {
	accounts       []*account
	budgeted       map[month]map[string]int64
	currency       *currencyFormat
	dateFormat     *string
	firstMonth     month
	flagNames      map[string]string
	groups         []*group
	id             string
	lastModified   time.Time
	lastMonth      month
	monthAge       map[month]int
	monthNotes     map[month]string
	movementGroups []*moneyMovementGroup
	movements      []*moneyMovement
	name           string
	payees         []*payee
	scheduled      []*scheduled
	transactions   []*transaction
}

type account struct {
	closed              bool
	deleted             bool
	directImportInError bool
	directImportLinked  bool
	id                  string
	lastReconciledAt    *time.Time
	name                string
	note                *string
	onBudget            bool
	transferPayeeID     string
	typ                 string
}

type group struct {
	categories []*category
	deleted    bool
	hidden     bool
	id         string
	internal   bool
	name       string
}

type category struct {
	creditCardAccountID string
	deleted             bool
	hidden              bool
	id                  string
	internal            bool
	name                string
	note                *string
	target              *target
}

// target is a category's goal. cadence follows the API's goal_cadence
// codes: 0 none, 1 monthly, 2 weekly, 13 yearly.
type target struct {
	amount        int64
	cadence       *int
	cadenceFreq   *int
	creationMonth month
	date          *string
	day           *int
	needsWhole    *bool
	snoozedAt     *time.Time
	typ           string
}

// payee categorization is one of the spec's history, fixed, or none;
// defaultCategoryID is set only for fixed.
type payee struct {
	categorization    string
	defaultCategoryID *string
	deleted           bool
	hidden            bool
	id                string
	name              string
	transferAccountID *string
}

type transaction struct {
	accountID               string
	amount                  int64
	approved                bool
	categoryID              *string
	cleared                 string
	date                    string
	deleted                 bool
	flagColor               *string
	id                      string
	importID                *string
	importPayeeName         *string
	importPayeeNameOriginal *string
	memo                    *string
	payeeID                 *string
	seq                     int64
	subs                    []*subtransaction
	transferAccountID       *string
	transferTransactionID   *string
}

type subtransaction struct {
	amount     int64
	categoryID *string
	deleted    bool
	id         string
	memo       *string
	payeeID    *string
}

type scheduled struct {
	accountID  string
	amount     int64
	categoryID *string
	dateFirst  string
	dateNext   string
	deleted    bool
	flagColor  *string
	frequency  string
	id         string
	memo       *string
	payeeID    *string
	subs       []*scheduledSub
}

type scheduledSub struct {
	amount     int64
	categoryID *string
	deleted    bool
	id         string
	memo       *string
	payeeID    *string
}

type moneyMovement struct {
	amount  int64
	from    *string
	groupID *string
	id      string
	month   *month
	movedAt *time.Time
	note    *string
	to      *string
	userID  *string
}

type moneyMovementGroup struct {
	createdAt time.Time
	id        string
	month     month
	note      *string
	userID    *string
}

// month counts calendar months from year zero so month arithmetic is
// integer arithmetic.
type month int

func monthOf(year int, m time.Month) month {
	return month(year*12 + int(m) - 1)
}

func monthOfTime(t time.Time) month {
	return monthOf(t.Year(), t.Month())
}

func monthOfDate(date string) month {
	parsed, _ := time.Parse(time.DateOnly, date)
	return monthOfTime(parsed)
}

func (m month) year() int            { return int(m) / 12 }
func (m month) calendar() time.Month { return time.Month(int(m)%12 + 1) }

func (m month) first() time.Time {
	return time.Date(m.year(), m.calendar(), 1, 0, 0, 0, 0, time.UTC)
}

func (m month) String() string { return m.first().Format(time.DateOnly) }

func (m month) days() int {
	return m.first().AddDate(0, 1, -1).Day()
}

func (m month) date(day int) string {
	return time.Date(m.year(), m.calendar(), day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

func (p *plan) months() []month {
	var months []month
	for m := p.firstMonth; m <= p.lastMonth; m++ {
		months = append(months, m)
	}
	return months
}

func (p *plan) account(id string) *account {
	for _, a := range p.accounts {
		if a.id == id && !a.deleted {
			return a
		}
	}
	return nil
}

func (p *plan) payee(id string) *payee {
	for _, py := range p.payees {
		if py.id == id && !py.deleted {
			return py
		}
	}
	return nil
}

func (p *plan) payeeNamed(name string) *payee {
	for _, py := range p.payees {
		if !py.deleted && strings.EqualFold(py.name, name) {
			return py
		}
	}
	return nil
}

func (p *plan) group(id string) *group {
	for _, g := range p.groups {
		if g.id == id && !g.deleted {
			return g
		}
	}
	return nil
}

// category returns a live category and its group.
func (p *plan) category(id string) (*category, *group) {
	for _, g := range p.groups {
		for _, c := range g.categories {
			if c.id == id && !c.deleted {
				return c, g
			}
		}
	}
	return nil, nil
}

func (p *plan) readyToAssign() *category {
	for _, g := range p.groups {
		for _, c := range g.categories {
			if c.internal && c.name == readyToAssignName {
				return c
			}
		}
	}
	return nil
}

func (p *plan) creditCardGroup() *group {
	for _, g := range p.groups {
		if g.internal && g.name == creditCardGroupName {
			return g
		}
	}
	return nil
}

func (p *plan) transaction(id string) *transaction {
	for _, tx := range p.transactions {
		if tx.id == id && !tx.deleted {
			return tx
		}
	}
	return nil
}

func (p *plan) liveTransactions() []*transaction {
	var live []*transaction
	for _, tx := range p.transactions {
		if !tx.deleted {
			live = append(live, tx)
		}
	}
	return live
}

// sortedTransactions orders the register as the API does, oldest first,
// with entry order breaking ties.
func sortedTransactions(list []*transaction) []*transaction {
	sorted := slices.Clone(list)
	slices.SortStableFunc(sorted, func(a, b *transaction) int {
		if c := strings.Compare(a.date, b.date); c != 0 {
			return c
		}
		return int(a.seq - b.seq)
	})
	return sorted
}

func (p *plan) setBudgeted(m month, categoryID string, amount int64) {
	if p.budgeted[m] == nil {
		p.budgeted[m] = map[string]int64{}
	}
	p.budgeted[m][categoryID] = amount
}

const (
	readyToAssignName   = "Inflow: Ready to Assign"
	creditCardGroupName = "Credit Card Payments"
	masterGroupName     = "Internal Master Category"
	startingBalanceName = "Starting Balance"
	transferPayeePrefix = "Transfer : "
	clearedCleared      = "cleared"
	clearedUncleared    = "uncleared"
	clearedReconciled   = "reconciled"
	splitCategoryName   = "Split"
)

func ptr[T any](v T) *T { return &v }

func clonePtr[T any](v *T) *T {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func (s *store) clone() *store {
	c := &store{counters: s.counters, now: s.now, userID: s.userID}
	for _, p := range s.plans {
		c.plans = append(c.plans, p.clone())
	}
	return c
}

func (p *plan) clone() *plan {
	c := *p
	c.currency = clonePtr(p.currency)
	c.dateFormat = clonePtr(p.dateFormat)
	c.flagNames = maps.Clone(p.flagNames)
	c.monthAge = maps.Clone(p.monthAge)
	c.monthNotes = maps.Clone(p.monthNotes)
	c.budgeted = make(map[month]map[string]int64, len(p.budgeted))
	for m, amounts := range p.budgeted {
		c.budgeted[m] = maps.Clone(amounts)
	}
	c.accounts = cloneEach(p.accounts, func(a account) account {
		a.note = clonePtr(a.note)
		a.lastReconciledAt = clonePtr(a.lastReconciledAt)
		return a
	})
	c.groups = cloneEach(p.groups, func(g group) group {
		g.categories = cloneEach(g.categories, func(cat category) category {
			cat.note = clonePtr(cat.note)
			if cat.target != nil {
				t := *cat.target
				t.cadence, t.cadenceFreq, t.day = clonePtr(t.cadence), clonePtr(t.cadenceFreq), clonePtr(t.day)
				t.date, t.needsWhole, t.snoozedAt = clonePtr(t.date), clonePtr(t.needsWhole), clonePtr(t.snoozedAt)
				cat.target = &t
			}
			return cat
		})
		return g
	})
	c.payees = cloneEach(p.payees, func(py payee) payee {
		py.transferAccountID, py.defaultCategoryID = clonePtr(py.transferAccountID), clonePtr(py.defaultCategoryID)
		return py
	})
	c.transactions = cloneEach(p.transactions, func(tx transaction) transaction {
		tx.categoryID, tx.flagColor, tx.importID = clonePtr(tx.categoryID), clonePtr(tx.flagColor), clonePtr(tx.importID)
		tx.importPayeeName, tx.importPayeeNameOriginal = clonePtr(tx.importPayeeName), clonePtr(tx.importPayeeNameOriginal)
		tx.memo, tx.payeeID = clonePtr(tx.memo), clonePtr(tx.payeeID)
		tx.transferAccountID, tx.transferTransactionID = clonePtr(tx.transferAccountID), clonePtr(tx.transferTransactionID)
		tx.subs = cloneEach(tx.subs, func(sub subtransaction) subtransaction {
			sub.categoryID, sub.memo, sub.payeeID = clonePtr(sub.categoryID), clonePtr(sub.memo), clonePtr(sub.payeeID)
			return sub
		})
		return tx
	})
	c.scheduled = cloneEach(p.scheduled, func(st scheduled) scheduled {
		st.categoryID, st.flagColor, st.memo, st.payeeID = clonePtr(st.categoryID), clonePtr(st.flagColor), clonePtr(st.memo), clonePtr(st.payeeID)
		st.subs = cloneEach(st.subs, func(sub scheduledSub) scheduledSub {
			sub.categoryID, sub.memo, sub.payeeID = clonePtr(sub.categoryID), clonePtr(sub.memo), clonePtr(sub.payeeID)
			return sub
		})
		return st
	})
	c.movements = cloneEach(p.movements, func(mm moneyMovement) moneyMovement {
		mm.from, mm.to, mm.groupID, mm.month = clonePtr(mm.from), clonePtr(mm.to), clonePtr(mm.groupID), clonePtr(mm.month)
		mm.movedAt, mm.note, mm.userID = clonePtr(mm.movedAt), clonePtr(mm.note), clonePtr(mm.userID)
		return mm
	})
	c.movementGroups = cloneEach(p.movementGroups, func(g moneyMovementGroup) moneyMovementGroup {
		g.note, g.userID = clonePtr(g.note), clonePtr(g.userID)
		return g
	})
	return &c
}

func cloneEach[T any](list []*T, copyValue func(T) T) []*T {
	if list == nil {
		return nil
	}
	out := make([]*T, len(list))
	for i, item := range list {
		v := copyValue(*item)
		out[i] = &v
	}
	return out
}
