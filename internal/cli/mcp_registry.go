package cli

// mcpEntry is where a leaf command stands with the MCP server: exposed as
// a tool, or excluded for a reason.
type mcpEntry interface{ mcpEntry() }

// mcpExposed serves the command as a tool described by its metadata.
type mcpExposed struct{ tool mcpTool }

// mcpExcluded keeps the command out of the server for good.
type mcpExcluded struct{ reason string }

func (mcpExposed) mcpEntry()  {}
func (mcpExcluded) mcpEntry() {}

const rawAPIReason = "raw API passthrough; tools return records in the command shapes instead"

// mcpRegistry states, for every leaf command by its path after the root,
// whether the MCP server exposes it. A test fails when a leaf is missing.
var mcpRegistry = map[string]mcpEntry{
	"accounts create":         mcpExposed{accountsCreateTool},
	"accounts get":            mcpExposed{accountsGetTool},
	"accounts list":           mcpExposed{accountsListTool},
	"api delete":              mcpExcluded{rawAPIReason},
	"api get":                 mcpExcluded{rawAPIReason},
	"api patch":               mcpExcluded{rawAPIReason},
	"api post":                mcpExcluded{rawAPIReason},
	"api put":                 mcpExcluded{rawAPIReason},
	"categories create":       mcpExposed{categoriesCreateTool},
	"categories get":          mcpExposed{categoriesGetTool},
	"categories list":         mcpExposed{categoriesListTool},
	"categories update":       mcpExposed{categoriesUpdateTool},
	"category-groups create":  mcpExposed{categoryGroupsCreateTool},
	"category-groups list":    mcpExposed{categoryGroupsListTool},
	"category-groups rename":  mcpExposed{categoryGroupsRenameTool},
	"completion":              mcpExcluded{"prints a shell completion script"},
	"config":                  mcpExcluded{"reports the CLI's configuration and where each value came from, which is the owner's concern: the server fixes its plan at start and names it in its instructions, plans_get returns it, and writes are always on"},
	"exit-codes":              mcpExcluded{"help topic; the server instructions carry the error categories"},
	"help":                    mcpExcluded{"prints command help"},
	"mcp":                     mcpExcluded{"the server itself"},
	"money-movements list":    mcpExposed{moneyMovementsListTool},
	"months assign":           mcpExposed{monthsAssignTool},
	"months cover":            mcpExposed{monthsCoverTool},
	"months fund":             mcpExposed{monthsFundTool},
	"months get":              mcpExposed{monthsGetTool},
	"months list":             mcpExposed{monthsListTool},
	"months move":             mcpExposed{monthsMoveTool},
	"output-formats":          mcpExcluded{"help topic; each tool's outputSchema describes its record fields from this topic"},
	"payees create":           mcpExposed{payeesCreateTool},
	"payees get":              mcpExposed{payeesGetTool},
	"payees list":             mcpExposed{payeesListTool},
	"payees rename":           mcpExposed{payeesRenameTool},
	"plans get":               mcpExposed{plansGetTool},
	"plans list":              mcpExposed{plansListTool},
	"plans status":            mcpExposed{plansStatusTool},
	"reports funding":         mcpExposed{reportsFundingTool},
	"reports spending":        mcpExposed{reportsSpendingTool},
	"scheduled get":           mcpExposed{scheduledGetTool},
	"scheduled list":          mcpExposed{scheduledListTool},
	"transactions approve":    mcpExposed{transactionsApproveTool},
	"transactions categorize": mcpExposed{transactionsCategorizeTool},
	"transactions clear":      mcpExposed{transactionsClearTool},
	"transactions create":     mcpExposed{transactionsCreateTool},
	"transactions delete":     mcpExposed{transactionsDeleteTool},
	"transactions flag":       mcpExposed{transactionsFlagTool},
	"transactions get":        mcpExposed{transactionsGetTool},
	"transactions import":     mcpExposed{transactionsImportTool},
	"transactions list":       mcpExposed{transactionsListTool},
	"transactions review":     mcpExposed{transactionsReviewTool},
	"transactions unclear":    mcpExposed{transactionsUnclearTool},
	"transactions update":     mcpExposed{transactionsUpdateTool},
}
