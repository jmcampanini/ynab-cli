package fakeynab

import (
	"time"
)

var usd = &currencyFormat{
	currencySymbol: "$", decimalDigits: 2, decimalSeparator: ".", displaySymbol: true,
	exampleFormat: "123,456.78", groupSeparator: ",", isoCode: "USD", symbolFirst: true,
}

// householdBudget is what the household assigns each month, in dollars,
// before the one-off assignments and moves.
var householdBudget = map[string]float64{
	"Rent": 1850, "Electric": 120, "Water": 55, "Internet": 80, "Phone": 95, "Car Insurance": 120, "Car Loan Payment": 350,
	"Groceries": 750, "Dining Out": 250, "Gas & Transit": 200, "Household Supplies": 120, "Personal Care": 60, "Pets": 90,
	"Entertainment": 100, "Hobbies": 75, "Gym": 45, "Subscriptions": 40,
	"Emergency Fund": 300, "Vacation": 250, "Holiday Gifts": 100, "Home Repairs": 150, "Medical": 100, "Coffee": 50,
}

func seedHousehold(st *store) *plan {
	cur := st.currentMonth()
	b := newSeeder(st, "Household", usd, "MM/DD/YYYY", cur-3, cur+1, 20260901)
	p := b.p
	p.flagNames = map[string]string{"red": "Reimbursable", "blue": "Tax deductible"}
	created := cur - 3
	monthly, weekly, yearly, every := 1, 2, 13, 1

	bills := b.group("Bills", false)
	b.category(bills, "Rent", &target{typ: "MF", amount: units(1850), cadence: &monthly, cadenceFreq: &every, creationMonth: created})
	b.category(bills, "Electric", &target{typ: "NEED", amount: units(150), cadence: &monthly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(false)})
	b.category(bills, "Water", nil)
	b.category(bills, "Internet", &target{typ: "NEED", amount: units(80), cadence: &monthly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(true)})
	b.category(bills, "Phone", &target{typ: "MF", amount: units(95), cadence: &monthly, cadenceFreq: &every, creationMonth: created})
	b.category(bills, "Car Insurance", &target{typ: "NEED", amount: units(1440), cadence: &yearly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(false), date: ptr((cur + 5).String())})
	b.category(bills, "Car Loan Payment", &target{typ: "DEBT", amount: units(350), cadence: &monthly, cadenceFreq: &every, creationMonth: created, day: ptr(15)})

	everyday := b.group("Everyday", false)
	b.category(everyday, "Groceries", &target{typ: "NEED", amount: units(800), cadence: &monthly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(true)})
	b.category(everyday, "Dining Out", nil)
	b.category(everyday, "Gas & Transit", &target{typ: "NEED", amount: units(220), cadence: &monthly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(false)})
	b.category(everyday, "Household Supplies", nil)
	b.category(everyday, "Personal Care", nil)
	b.category(everyday, "Pets", &target{typ: "MF", amount: units(90), cadence: &monthly, cadenceFreq: &every, creationMonth: created})

	fun := b.group("Fun", false)
	b.category(fun, "Entertainment", nil)
	b.category(fun, "Hobbies", &target{typ: "TB", amount: units(300), creationMonth: created})
	b.category(fun, "Gym", &target{typ: "MF", amount: units(45), cadence: &monthly, cadenceFreq: &every, creationMonth: created})
	b.category(fun, "Subscriptions", &target{typ: "NEED", amount: units(40), cadence: &monthly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(true)})
	b.category(fun, "Old Hobby", nil).hidden = true

	goals := b.group("Savings Goals", false)
	b.category(goals, "Emergency Fund", &target{typ: "TB", amount: units(25000), creationMonth: created})
	b.category(goals, "Vacation", &target{typ: "TBD", amount: units(3000), creationMonth: created, date: ptr((cur + 7).String())})
	b.category(goals, "Holiday Gifts", &target{typ: "NEED", amount: units(1200), cadence: &yearly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(false), date: ptr(nextDecember(cur).String())})
	b.category(goals, "Home Repairs", &target{typ: "TB", amount: units(2000), creationMonth: created})
	snoozed := cur.first().Add(8 * time.Hour)
	if snoozed.After(st.now) {
		snoozed = st.now
	}
	b.category(goals, "Medical", &target{typ: "NEED", amount: units(100), cadence: &monthly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(true), snoozedAt: &snoozed})
	b.category(goals, "Coffee", &target{typ: "NEED", amount: units(15), cadence: &weekly, cadenceFreq: &every, creationMonth: created, needsWhole: ptr(true), day: ptr(int(time.Monday))})

	archive := b.group("Archive", true)
	b.category(archive, "Wedding", nil)
	b.category(archive, "Old Car Fund", nil)

	b.account("Checking", "checking", units(4200)).note = ptr("Joint account")
	b.account("Savings", "savings", units(11500))
	b.account("Visa Rewards", "creditCard", units(-640.25))
	b.account("Cash", "cash", units(180))
	b.account("Brokerage", "otherAsset", units(25000))
	b.account("Car Loan", "otherLiability", units(-14500))
	b.account("Old Credit Union", "checking", units(850))
	reconciled := (cur - 2).first().AddDate(0, 1, -1).Add(18 * time.Hour)
	for _, name := range []string{"Checking", "Visa Rewards"} {
		b.accounts[name].lastReconciledAt = ptr(reconciled)
		b.accounts[name].directImportLinked = true
	}
	b.accounts["Savings"].directImportLinked = true
	b.accounts["Savings"].directImportInError = true

	order := []string{
		"Rent", "Electric", "Water", "Internet", "Phone", "Car Insurance", "Car Loan Payment",
		"Groceries", "Dining Out", "Gas & Transit", "Household Supplies", "Personal Care", "Pets",
		"Entertainment", "Hobbies", "Gym", "Subscriptions", "Old Hobby",
		"Emergency Fund", "Vacation", "Holiday Gifts", "Home Repairs", "Medical", "Coffee", "Wedding", "Old Car Fund",
	}
	for m := cur - 3; m <= cur; m++ {
		amounts := map[string]float64{}
		for name, amount := range householdBudget {
			amounts[name] = amount
		}
		if m == cur-3 {
			amounts["Emergency Fund"] += 14000
			amounts["Vacation"] += 600
			amounts["Home Repairs"] += 500
			amounts["Medical"] += 200
			amounts["Old Hobby"] = 50
			amounts["Wedding"] = 200
			amounts["Old Car Fund"] = 150
		}
		if m == cur-1 {
			amounts["Vacation"] += 300
		}
		b.assign(m, amounts, order)
	}
	b.move(cur-1, 20, "Hobbies", "Dining Out", 40, "Cover dining out")
	b.move(cur, 1, "Hobbies", "Coffee", 10, "More coffee")
	p.monthNotes[cur-1] = "Vacation month"
	p.monthAge = map[month]int{cur - 3: 18, cur - 2: 22, cur - 1: 25, cur: 27}

	start := cur - 3
	b.add(entry{account: "Old Credit Union", month: start, day: 3, amount: units(-850), transferTo: "Checking", memo: "Closing account"})
	b.accounts["Old Credit Union"].closed = true
	b.accounts["Old Credit Union"].lastReconciledAt = ptr(start.first().AddDate(0, 0, 2).Add(17 * time.Hour))

	b.householdSpecials()
	for m := start; m <= cur; m++ {
		b.householdMonth(m)
	}
	b.householdCurrent()
	b.householdScheduled()
	b.payee("Old Gym")
	b.payee("Home Insurance Co")
	return p
}

func nextDecember(cur month) month {
	december := monthOf(cur.year(), time.December)
	if december <= cur {
		december += 12
	}
	return december
}

func (b *seeder) householdMonth(m month) {
	name := m.calendar().String()
	fixed := []entry{
		{account: "Checking", day: 1, amount: units(5600), payee: "Acme Corp Payroll", category: readyToAssignName, memo: "Salary"},
		{account: "Checking", day: 1, amount: units(-1850), payee: "Maple Street Apartments", category: "Rent", memo: "Rent " + name},
		{account: "Checking", day: 2, amount: units(-300), transferTo: "Savings", memo: "Monthly savings"},
		{account: "Checking", day: 3, amount: units(-120), payee: "State Farm", category: "Car Insurance"},
		{account: "Checking", day: 5, amount: units(-100), transferTo: "Cash", memo: "ATM withdrawal"},
		{account: "Visa Rewards", day: 8, amount: units(-15.49), payee: "Netflix", category: "Subscriptions"},
		{account: "Checking", day: 10, amount: units(-79.99), payee: "Comcast", category: "Internet"},
		{account: "Visa Rewards", day: 12, amount: units(-11.99), payee: "Spotify", category: "Subscriptions"},
		{account: "Checking", day: 14, amount: units(-95), payee: "Verizon Wireless", category: "Phone"},
		{account: "Checking", day: 15, amount: units(-350), transferTo: "Car Loan", category: "Car Loan Payment", memo: "Auto loan payment"},
		{account: "Visa Rewards", day: 17, amount: units(-44.99), payee: "Planet Fitness", category: "Gym"},
		{account: "Checking", day: 18, amount: b.amount(90, 140), payee: "PG&E", category: "Electric"},
		{account: "Checking", day: 20, amount: b.amount(45, 60), payee: "City Water", category: "Water"},
		{account: "Savings", day: 28, amount: -b.amount(3, 9), payee: "Ally Bank Interest", category: readyToAssignName},
	}
	if m < b.cur {
		fixed = append(fixed, entry{account: "Brokerage", day: m.days(), amount: -b.amount(-400, 900), payee: "Reconciliation Balance Adjustment", memo: "Market value"})
	}
	for _, e := range fixed {
		e.month = m
		b.add(e)
	}

	variable := []struct {
		account, payee, category string
		count, lo, hi            int
	}{
		{"Visa Rewards", "Whole Foods", "Groceries", 3, 60, 160},
		{"Checking", "Trader Joe's", "Groceries", 3, 40, 110},
		{"Visa Rewards", "Safeway", "Groceries", 2, 30, 90},
		{"Cash", "Farmers Market", "Groceries", 2, 15, 35},
		{"Visa Rewards", "Chipotle", "Dining Out", 4, 11, 18},
		{"Visa Rewards", "Local Pizza Co", "Dining Out", 2, 25, 45},
		{"Visa Rewards", "Thai Basil", "Dining Out", 2, 30, 60},
		{"Cash", "Corner Deli", "Dining Out", 1, 8, 15},
		{"Visa Rewards", "Starbucks", "Coffee", 8, 4, 8},
		{"Visa Rewards", "Shell", "Gas & Transit", 2, 35, 65},
		{"Checking", "Chevron", "Gas & Transit", 1, 30, 60},
		{"Visa Rewards", "Uber", "Gas & Transit", 3, 12, 30},
		{"Visa Rewards", "Target", "Household Supplies", 1, 20, 60},
		{"Checking", "Home Depot", "Household Supplies", 1, 25, 90},
		{"Visa Rewards", "CVS Pharmacy", "Personal Care", 1, 10, 40},
		{"Cash", "Great Clips", "Personal Care", 1, 22, 30},
		{"Visa Rewards", "Petco", "Pets", 1, 30, 70},
		{"Visa Rewards", "Regal Cinemas", "Entertainment", 1, 25, 45},
		{"Visa Rewards", "Steam", "Entertainment", 1, 10, 60},
		{"Visa Rewards", "Ticketmaster", "Entertainment", 1, 40, 90},
		{"Visa Rewards", "Etsy", "Hobbies", 1, 15, 50},
	}
	for _, v := range variable {
		for i, day := range b.spread(m, v.count) {
			e := entry{month: m, day: day, account: v.account, payee: v.payee, category: v.category, amount: b.amount(v.lo, v.hi)}
			if v.payee == "Chipotle" && i == 0 {
				e.flag, e.memo = "red", "Client lunch"
			}
			b.add(e)
		}
	}
	for _, day := range b.spread(m, 1) {
		b.add(entry{month: m, day: day, account: "Visa Rewards", payee: "Costco", memo: "Monthly stock-up",
			split: []line{{category: "Groceries", amount: b.amount(120, 200)}, {category: "Household Supplies", amount: b.amount(40, 90), memo: "Paper goods"}}})
	}
	for _, day := range b.spread(m, 1) {
		b.add(entry{month: m, day: day, account: "Visa Rewards", payee: "Amazon",
			split: []line{{category: "Household Supplies", amount: b.amount(15, 40)}, {category: "Hobbies", amount: b.amount(10, 30), memo: "Yarn"}}})
	}
	if m < b.cur {
		b.add(entry{month: m, day: 23, account: "Checking", payee: "Venmo", category: "Dining Out", amount: b.amount(20, 40), memo: "Dinner with Sam"})
		b.add(entry{month: m, day: 26, account: "Checking", payee: "Acme Corp", category: "Dining Out", amount: -b.amount(30, 80), memo: "Lunch reimbursement", flag: "red"})
		payDay := m.date(22)
		owed := b.balanceOn("Visa Rewards", payDay)
		b.add(entry{month: m, day: 22, account: "Checking", amount: owed, transferTo: "Visa Rewards", memo: "Card payment"})
	}
}

func (b *seeder) householdSpecials() {
	cur := b.cur
	specials := []entry{
		{month: cur - 3, day: 9, account: "Checking", payee: "Grandma", category: readyToAssignName, amount: units(200), memo: "Birthday gift"},
		{month: cur - 2, day: 9, account: "Checking", payee: "Dr. Patel Dental", category: "Medical", amount: units(-220), memo: "Cleaning and x-rays", flag: "blue"},
		{month: cur - 2, day: 12, account: "Visa Rewards", payee: "Banfield Pet Hospital", category: "Pets", amount: units(-185), memo: "Annual checkup"},
		{month: cur - 2, day: 16, account: "Checking", payee: "Freelance Client", category: readyToAssignName, amount: units(650), memo: "Website project"},
		{month: cur - 1, day: 6, account: "Visa Rewards", payee: "Delta Air Lines", category: "Vacation", amount: units(-420), memo: "Flights", flag: "blue"},
		{month: cur - 1, day: 7, account: "Visa Rewards", payee: "Airbnb", category: "Vacation", amount: units(-380), memo: "Lake cabin"},
		{month: cur - 1, day: 11, account: "Visa Rewards", payee: "Target", memo: "Gifts and supplies",
			split: []line{{category: "Holiday Gifts", amount: units(-85)}, {category: "Household Supplies", amount: units(-22.5)}}},
		{month: cur - 1, day: 19, account: "Checking", payee: "Freelance Client", category: readyToAssignName, amount: units(400), memo: "Logo design"},
		{month: cur - 1, day: 25, account: "Checking", payee: "Venmo", amount: units(-45), memo: "?"},
		{month: cur - 2, day: 24, account: "Checking", payee: "Library Book Sale", category: "Hobbies", amount: units(-12)},
	}
	for _, e := range specials {
		b.add(e)
	}
}

// householdCurrent adds the entries that make the current month
// interesting from its first day: two categories pushed into
// overspending, and a batch of fresh imports awaiting approval, some
// without a category.
func (b *seeder) householdCurrent() {
	cur := b.cur
	l := computeLedger(b.p, cur)
	overspend := func(category string, extra float64) int64 {
		available := l.cells[cur][b.categories[category].id].available
		return -(max(available, 0) + units(extra))
	}
	b.add(entry{month: cur, day: 1, account: "Visa Rewards", payee: "Sushi Zen", category: "Dining Out", amount: overspend("Dining Out", 37.5), memo: "Anniversary dinner"})
	b.add(entry{month: cur, day: 1, account: "Visa Rewards", payee: "Ticketmaster", category: "Entertainment", amount: overspend("Entertainment", 48), memo: "Concert tickets"})
	b.add(entry{month: cur, day: 1, account: "Cash", payee: "Farmers Market", amount: units(-14), memo: "forgot to categorize"})

	yesterday := max(1, b.today-1)
	imports := []entry{
		{account: "Visa Rewards", payee: "Amazon", category: "Household Supplies", amount: units(-23.47), imported: "AMZN Mktp US*2K4L19", day: yesterday},
		{account: "Visa Rewards", payee: "Whole Foods", category: "Groceries", amount: units(-86.12), imported: "WHOLEFDS MKT #10234", day: yesterday},
		{account: "Checking", payee: "Blue Bottle Coffee", amount: units(-6.5), imported: "SQ *BLUE BOTTLE COFFEE", day: b.today},
		{account: "Visa Rewards", payee: "Uber", category: "Gas & Transit", amount: units(-18.4), imported: "UBER *TRIP HELP.UBER.COM", day: b.today},
		{account: "Checking", payee: "Steam", amount: units(-29.99), imported: "PAYPAL *STEAMGAMES", day: b.today, flag: "purple"},
		{account: "Visa Rewards", payee: "Shell", category: "Gas & Transit", amount: units(-52.3), imported: "SHELL OIL 57444", day: b.today},
		{account: "Checking", payee: "Acme Corp", amount: units(64.2), imported: "ACME CORP EXP REIMB", day: b.today, memo: "Expense report"},
	}
	for _, e := range imports {
		e.month, e.unapproved, e.cleared = cur, true, clearedUncleared
		b.add(e)
	}
}

func (b *seeder) householdScheduled() {
	cur := b.cur
	first := (cur - 3).date(1)
	b.schedule("Checking", "Maple Street Apartments", -1850, "Rent", "monthly", first, b.nextMonthly(1), "", "", nil)
	b.schedule("Checking", "Acme Corp Payroll", 5600, readyToAssignName, "monthly", first, b.nextMonthly(1), "Salary", "", nil)
	b.schedule("Checking", transferPayeePrefix+"Savings", -300, "", "monthly", (cur - 3).date(2), b.nextMonthly(2), "Monthly savings", "", nil)
	b.schedule("Checking", transferPayeePrefix+"Car Loan", -350, "Car Loan Payment", "monthly", (cur - 3).date(15), b.nextMonthly(15), "Auto loan payment", "", nil)
	b.schedule("Visa Rewards", "Netflix", -15.49, "Subscriptions", "monthly", (cur - 3).date(8), b.nextMonthly(8), "", "", nil)
	b.schedule("Visa Rewards", "Amazon", -139, "Subscriptions", "yearly", (cur - 8).date(14), (cur + 4).date(14), "Prime membership", "blue", nil)
	b.schedule("Visa Rewards", "Costco", -250, "", "monthly", (cur - 2).date(26), b.nextMonthly(26), "Bulk run", "",
		[]line{{category: "Groceries", amount: units(-180)}, {category: "Household Supplies", amount: units(-70), memo: "Paper goods"}})
	b.schedule("Visa Rewards", "Planet Fitness", -44.99, "Gym", "monthly", (cur - 3).date(17), b.nextMonthly(17), "", "", nil)
}
