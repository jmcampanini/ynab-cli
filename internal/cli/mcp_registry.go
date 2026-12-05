package cli

// mcpEntry is where a leaf command stands with the MCP server: exposed as
// a tool, excluded for a reason, or pending until its metadata exists.
type mcpEntry interface{ mcpEntry() }

// mcpExposed serves the command as a tool described by its metadata.
type mcpExposed struct{ tool mcpTool }

// mcpExcluded keeps the command out of the server for good.
type mcpExcluded struct{ reason string }

// mcpPending is a command that should become a tool once it has metadata.
type mcpPending struct{}

func (mcpExposed) mcpEntry()  {}
func (mcpExcluded) mcpEntry() {}
func (mcpPending) mcpEntry()  {}

const rawAPIReason = "raw API passthrough; tools return records in the command shapes instead"

// mcpRegistry states, for every leaf command by its path after the root,
// whether the MCP server exposes it. A test fails when a leaf is missing.
var mcpRegistry = map[string]mcpEntry{
	"accounts create":         mcpPending{},
	"accounts get":            mcpPending{},
	"accounts list":           mcpExposed{accountsListTool},
	"api delete":              mcpExcluded{rawAPIReason},
	"api get":                 mcpExcluded{rawAPIReason},
	"api patch":               mcpExcluded{rawAPIReason},
	"api post":                mcpExcluded{rawAPIReason},
	"api put":                 mcpExcluded{rawAPIReason},
	"categories create":       mcpPending{},
	"categories get":          mcpExposed{categoriesGetTool},
	"categories list":         mcpExposed{categoriesListTool},
	"categories update":       mcpExposed{categoriesUpdateTool},
	"category-groups create":  mcpPending{},
	"category-groups list":    mcpExposed{categoryGroupsListTool},
	"category-groups rename":  mcpPending{},
	"completion":              mcpExcluded{"prints a shell completion script"},
	"config":                  mcpExcluded{"reports the CLI's configuration; the server fixes its plan at start, names it in its instructions, and ignores allow_writes"},
	"exit-codes":              mcpExcluded{"help topic; the server instructions carry the error categories"},
	"help":                    mcpExcluded{"prints command help"},
	"mcp":                     mcpExcluded{"the server itself"},
	"money-movements list":    mcpPending{},
	"months assign":           mcpPending{},
	"months cover":            mcpPending{},
	"months fund":             mcpExposed{monthsFundTool},
	"months get":              mcpPending{},
	"months list":             mcpPending{},
	"months move":             mcpPending{},
	"output-formats":          mcpExcluded{"help topic; each tool's outputSchema describes its record fields from this topic"},
	"payees create":           mcpPending{},
	"payees get":              mcpPending{},
	"payees list":             mcpPending{},
	"payees rename":           mcpPending{},
	"plans get":               mcpPending{},
	"plans list":              mcpPending{},
	"plans status":            mcpExposed{plansStatusTool},
	"reports funding":         mcpPending{},
	"reports spending":        mcpExposed{reportsSpendingTool},
	"scheduled get":           mcpPending{},
	"scheduled list":          mcpPending{},
	"transactions approve":    mcpExposed{transactionsApproveTool},
	"transactions categorize": mcpPending{},
	"transactions clear":      mcpPending{},
	"transactions create":     mcpExposed{transactionsCreateTool},
	"transactions delete":     mcpPending{},
	"transactions flag":       mcpPending{},
	"transactions get":        mcpExposed{transactionsGetTool},
	"transactions import":     mcpPending{},
	"transactions list":       mcpExposed{transactionsListTool},
	"transactions review":     mcpPending{},
	"transactions unclear":    mcpPending{},
	"transactions update":     mcpPending{},
}
