// Package fakeynab is a stateful, deterministic fake of the YNAB API v1
// for tests and experiments that must not touch the real, rate-limited
// API. It serves the API under /v1 with the wire format of the official
// OpenAPI spec (https://api.ynab.com/papi/open_api_spec.yaml): amounts in
// milliunits with their *_formatted and *_currency companions, the data
// and error envelopes, server_knowledge, and delta requests through
// last_knowledge_of_server.
//
// Endpoints under /v1, each requiring "Authorization: Bearer <token>"
// with any non-empty token:
//
//	GET    /user
//	GET    /plans                                   (include_accounts)
//	GET    /plans/{plan_id}                         (last_knowledge_of_server)
//	GET    /plans/{plan_id}/settings
//	GET    /plans/{plan_id}/accounts                (last_knowledge_of_server)
//	POST   /plans/{plan_id}/accounts
//	GET    /plans/{plan_id}/accounts/{account_id}
//	GET    /plans/{plan_id}/accounts/{account_id}/transactions
//	GET    /plans/{plan_id}/categories              (last_knowledge_of_server)
//	POST   /plans/{plan_id}/categories
//	GET    /plans/{plan_id}/categories/{category_id}
//	PATCH  /plans/{plan_id}/categories/{category_id}
//	GET    /plans/{plan_id}/categories/{category_id}/transactions
//	POST   /plans/{plan_id}/category_groups
//	PATCH  /plans/{plan_id}/category_groups/{category_group_id}
//	GET    /plans/{plan_id}/payees                  (last_knowledge_of_server)
//	POST   /plans/{plan_id}/payees
//	GET    /plans/{plan_id}/payees/{payee_id}
//	PATCH  /plans/{plan_id}/payees/{payee_id}
//	GET    /plans/{plan_id}/payees/{payee_id}/transactions
//	GET    /plans/{plan_id}/payee_locations
//	GET    /plans/{plan_id}/months                  (last_knowledge_of_server)
//	GET    /plans/{plan_id}/months/{month}
//	GET    /plans/{plan_id}/months/{month}/categories/{category_id}
//	PATCH  /plans/{plan_id}/months/{month}/categories/{category_id}
//	GET    /plans/{plan_id}/months/{month}/transactions
//	GET    /plans/{plan_id}/months/{month}/money_movements
//	GET    /plans/{plan_id}/months/{month}/money_movement_groups
//	GET    /plans/{plan_id}/money_movements         (last_knowledge_of_server)
//	GET    /plans/{plan_id}/money_movement_groups   (last_knowledge_of_server)
//	GET    /plans/{plan_id}/transactions            (since_date, until_date, type, last_knowledge_of_server)
//	POST   /plans/{plan_id}/transactions            (transaction or transactions)
//	PATCH  /plans/{plan_id}/transactions
//	POST   /plans/{plan_id}/transactions/import
//	GET    /plans/{plan_id}/transactions/{transaction_id}
//	PUT    /plans/{plan_id}/transactions/{transaction_id}
//	DELETE /plans/{plan_id}/transactions/{transaction_id}
//	GET    /plans/{plan_id}/scheduled_transactions  (last_knowledge_of_server)
//	GET    /plans/{plan_id}/scheduled_transactions/{scheduled_transaction_id}
//
// The transaction listings take since_date, until_date, and type
// (unapproved or uncategorized) and default since_date to one year back,
// except the month listing. plan_id also accepts "last-used" and
// "default", both meaning the first plan; month accepts "current".
// Any other route answers 404.1 not_found, including these endpoints of
// the real API, which the fake does not implement:
//
//   - POST, PUT, and DELETE of scheduled transactions
//   - DELETE /plans/{plan_id}/payees/{payee_id}
//   - GET /plans/{plan_id}/payee_locations/{id} and
//     GET /plans/{plan_id}/payees/{payee_id}/payee_locations
//   - the legacy /budgets paths, which the current spec replaced with
//     /plans
//
// Requests use the scheme "Bearer" in any letter case.
//
// Control endpoints, outside /v1 and without authentication:
//
//	GET  /_fake/health    200 when serving
//	GET  /_fake/requests  every request outside /_fake since start or reset, in order
//	GET  /_fake/state     canonical JSON of the whole state
//	POST /_fake/reset     restore the seed and clear the request log
//
// The request log keeps each body as parsed JSON, null when empty, or a
// JSON string of the raw text when it does not parse.
//
// Determinism: the seed and every "now" derive from Options.Now, read in
// UTC, and new IDs come from one counter per entity kind, so the same
// requests against the same Now give the same responses and the same
// state.
//
// Simplifications versus the real API:
//
//   - Budget math: a category's available is its carryover plus assigned
//     plus activity, where carryover is the previous month's available
//     floored at zero. Ready to assign for a month is all income and
//     uncategorized activity through that month, less everything assigned
//     through that month and the overspending of earlier months. For the
//     current month and later ones, what is already assigned in later
//     months is also deducted; past months keep the value they closed
//     with. Uncategorized activity on plan accounts is charged to ready to
//     assign in its month.
//   - Credit cards: spending on a card is treated like cash spending.
//     Credit card payment categories exist, but they only hold what is
//     assigned to them and never receive activity, and overspending on a
//     card is treated as cash overspending. A card's starting balance is
//     income like any other account's, so a card opened with debt lowers
//     ready to assign.
//   - Targets: monthly funding and debt targets need the target from the
//     month's assignment. Monthly and weekly NEED targets need the target,
//     or the target once per goal_day weekday in the month, from the
//     month's assignment when goal_needs_whole_amount is true (set aside)
//     and from carryover plus assignment when it is false (refill).
//     Balance targets need the target from carryover plus assignment.
//     By-date balance targets and yearly NEED targets accumulate whatever
//     goal_needs_whole_amount says: they need the carryover plus an even
//     share of what is left over the months through the target date.
//     Underfunded is what is needed less what is funded, so a negative
//     assignment raises it; overall funded is floored at zero. A target
//     snoozed in a month asks for nothing that month. A new target created
//     from goal_target alone is a monthly NEED with
//     goal_needs_whole_amount true.
//   - Assigning money records a money movement from or to ready to assign
//     in a new money movement group.
//   - Imports: POST /transactions/import always imports nothing, as the
//     spec now documents. Created transactions with an import_id are not
//     matched against existing ones, so matched_transaction_id is null.
//   - Transfers on split lines are refused with 400.
//   - Dates: a transaction may not be dated in the future or before the
//     plan's first month. Months outside first_month..last_month answer
//     404; the plan's month range never grows.
//   - Payees: categorization and default_category_id are stored and
//     validated as the spec's SavePayee describes, but a fixed category
//     is not applied to new transactions. There are no payee locations or
//     rename rules.
//   - Accounts: debt_* fields are empty or null; age_of_money is a fixed
//     seed value per month, null for months without one.
//   - Delta requests stamp an entity with a new server knowledge whenever
//     its rendering changes, derived amounts included. Transactions and
//     scheduled transactions are compared on their own fields only, so a
//     renamed account, payee, or category does not mark them.
//   - The rate limit, when enabled, counts requests per token since start
//     or reset rather than over a rolling hour, since the fake's clock
//     does not move.
//   - Bulk updates that name an unknown transaction answer 400 for the
//     whole request; nothing is applied.
//
// Verified against the real API on 2026-12-05, on a scratch plan. Each
// item says what the real API did and what the fake does instead; the
// fake's behavior is unchanged.
//
//   - type=uncategorized: the real API returned transfers between plan
//     accounts and tracking-account entries along with uncategorized
//     transactions, as the fake does, so a client must filter them out
//     itself.
//   - Split transactions: an existing transaction turned into a split by
//     PATCH /transactions carrying subtransactions and category_id null
//     kept its ID, cleared state, approval, and flag, as in the fake.
//   - Duplicate import IDs: a create whose import_id is already on a
//     transaction of the account answered 409, as in the fake.
//   - last_modified_on: the real API's plan did not change it across
//     about 30 writes in five minutes. The fake changes it on every
//     write.
//   - A created transaction with no category: the real API returns
//     category_name "Uncategorized" with category_id null. The fake
//     returns a null category_name.
//   - A create carrying import_id: the real API sets import_payee_name to
//     the payee name. The fake leaves it null.
//   - A split parent's category_id: the real API returns the ID of the
//     plan's internal "Split" category. The fake returns null.
//   - Target underfunded amounts: the real API rounds them up to the
//     cent; 120.00 over 7 months gave 17.15. The fake rounds up to the
//     milliunit, giving 17.143, shown as 17.14.
//   - Error details: the real API answered 404 with "Resource not
//     found"; 409 with "a transaction with the same import_id already
//     exists on the specified account"; a bad date with 400 "date must
//     not be in the future or over 5 years ago"; goal_frequency weekly
//     with a date with "goal frequency can only be combined with
//     goal_target_date when monthly or yearly"; and goal_frequency
//     without goal_target with "goal target is required when
//     goal_frequency is specified". The fake's details are its own
//     wording, and its date rule is the plan's first month instead of
//     five years.
//   - The month range: assigning in a future month extended the plan, so
//     last_month became that month and the export gained the month after
//     it. The fake's month range never grows, and months past last_month
//     answer 404.
//   - Rate limits: the real API sent no rate-limit header. The fake sends
//     none either.
//
// Unverified against the real API: these behaviors follow the CLI's
// fixtures or a reading of the spec that its text does not settle.
//
//   - The amounts on the Inflow: Ready to Assign category. The fake
//     reports zero assigned, activity, and available in every month, as
//     the CLI's fixtures show; income appears only in the month totals.
//   - Ready to assign in past months once later months have assignments,
//     and whether a negative assignment in a later month adds back.
//   - goal_under_funded for a snoozed target, and the goal math above in
//     general, including weekly targets; the rounding of underfunded is
//     known to differ, as listed above.
//   - Whether the API records a money movement for each assigned-amount
//     change, and how it groups them.
//   - Whether payee categorization may change on transfer payees, and
//     whether leaving "fixed" clears default_category_id.
//   - The detail text of every error not listed above; only the status,
//     id, and name come from the documentation.
package fakeynab
