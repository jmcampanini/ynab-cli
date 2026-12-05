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
// Any other route answers 404.1 not_found.
//
// Control endpoints, outside /v1 and without authentication:
//
//	GET  /_fake/health    200 when serving
//	GET  /_fake/requests  every /v1 request since start or reset, in order
//	GET  /_fake/state     canonical JSON of the whole state
//	POST /_fake/reset     restore the seed and clear the request log
//
// Determinism: the seed and every "now" derive from Options.Now, and new
// IDs come from one counter per entity kind, so the same requests
// against the same Now give the same responses and the same state.
//
// Simplifications versus the real API:
//
//   - Budget math: a category's available is its carryover plus assigned
//     plus activity, where carryover is the previous month's available
//     floored at zero. Ready to assign for a month is all income and
//     uncategorized activity through that month, less everything assigned
//     through that month and the overspending of earlier months.
//     Assigning in a future month does not lower an earlier month's ready
//     to assign. Uncategorized activity on plan accounts is charged to
//     ready to assign in its month.
//   - Credit cards: spending on a card is treated like cash spending.
//     Credit card payment categories exist, but they only hold what is
//     assigned to them and never receive activity, and overspending on a
//     card is treated as cash overspending.
//   - The Inflow: Ready to Assign category reports zero amounts in every
//     month; income appears in the month totals instead.
//   - Targets: monthly funding and debt targets ask for the target each
//     month; set-aside needs ask for the target from the month's
//     assignment, refill needs and balance targets count the carryover;
//     by-date and yearly targets spread what is left evenly over the
//     months to the target date; weekly needs ask for the target once per
//     occurrence of goal_day in the month. A target snoozed in a month
//     asks for nothing that month. A new target created from goal_target
//     alone is a monthly NEED with goal_needs_whole_amount true.
//   - Assigning money records a money movement from or to ready to assign
//     in a new money movement group. The real API's recording rules are
//     not documented.
//   - Imports: POST /transactions/import always imports nothing, as the
//     spec now documents. Created transactions with an import_id are not
//     matched against existing ones, so matched_transaction_id is null.
//   - Transfers on split lines are refused with 400.
//   - Dates: a transaction may not be dated in the future or before the
//     plan's first month. Months outside first_month..last_month answer
//     404; the plan's month range never grows.
//   - Payees: default_category_id is always null, categorization is
//     "history" ("none" for transfer payees), and there are no payee
//     locations or rename rules.
//   - Accounts: debt_* fields are empty or null; age_of_money is a fixed
//     seed value per month, null for months without one.
//   - Delta requests stamp an entity with a new server knowledge whenever
//     its rendering changes, derived amounts included.
//   - The rate limit, when enabled, counts requests per token since start
//     or reset rather than over a rolling hour, since the fake's clock
//     does not move.
//   - Bulk updates that name an unknown transaction answer 400 for the
//     whole request; nothing is applied.
package fakeynab
