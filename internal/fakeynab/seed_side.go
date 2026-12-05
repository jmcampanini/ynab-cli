package fakeynab

var eur = &currencyFormat{
	currencySymbol: "€", decimalDigits: 2, decimalSeparator: ",", displaySymbol: true,
	exampleFormat: "123.456,78", groupSeparator: ".", isoCode: "EUR", symbolFirst: false,
}

// seedSideBusiness builds a small euro plan with two months of history,
// so plan selection and currency formatting have a second case.
func seedSideBusiness(st *store) *plan {
	cur := st.currentMonth()
	b := newSeeder(st, "Side Business", eur, "DD.MM.YYYY", cur-1, cur+1, 20250101)
	monthly, every := 1, 1

	operating := b.group("Operating", false)
	b.category(operating, "Software", &target{typ: "MF", amount: units(64), cadence: &monthly, cadenceFreq: &every, creationMonth: cur - 1})
	b.category(operating, "Equipment", nil)
	b.category(operating, "Travel", nil)
	taxes := b.group("Taxes", false)
	b.category(taxes, "Income Tax", &target{typ: "TB", amount: units(3000), creationMonth: cur - 1})

	b.account("Business Checking", "checking", units(2400))
	b.account("Tax Savings", "savings", units(1000))

	order := []string{"Software", "Equipment", "Travel", "Income Tax"}
	b.assign(cur-1, map[string]float64{"Software": 64, "Travel": 100, "Income Tax": 1000}, order)
	b.assign(cur, map[string]float64{"Software": 64, "Equipment": 250, "Travel": 50, "Income Tax": 400}, order)

	for m := cur - 1; m <= cur; m++ {
		for _, e := range []entry{
			{day: 1, account: "Business Checking", payee: "Northwind Traders", category: readyToAssignName, amount: units(1800), memo: "Retainer"},
			{day: 4, account: "Business Checking", payee: "Adobe", category: "Software", amount: units(-59.99)},
			{day: 6, account: "Business Checking", payee: "GitHub", category: "Software", amount: units(-4)},
			{day: 20, account: "Business Checking", transferTo: "Tax Savings", amount: units(-400), memo: "Quarterly set-aside"},
		} {
			e.month = m
			b.add(e)
		}
	}
	b.add(entry{month: cur - 1, day: 12, account: "Business Checking", payee: "Deutsche Bahn", category: "Travel", amount: units(-89.9), memo: "Client visit"})
	b.add(entry{month: cur, day: 1, account: "Business Checking", payee: "Media Markt", category: "Equipment", amount: units(-249), memo: "Monitor"})
	b.schedule("Business Checking", "Adobe", -59.99, "Software", "monthly", (cur - 1).date(4), b.nextMonthly(4), "", "", nil)
	return b.p
}
