package config

import "strconv"

// DefaultMonth selects the current month when a month operand is omitted.
const DefaultMonth = "current"

// DefaultRecordLimit caps a read when neither --limit nor --all is supplied.
const DefaultRecordLimit = 1000

// DefaultMCPRecordLimit caps a collection tool's records when the call sets
// neither limit nor all. It keeps a typical result's text under the 20 KB
// that agent harnesses commonly show a model before cutting it.
const DefaultMCPRecordLimit = 40

// DefaultListen is the loopback address the MCP server listens on.
const DefaultListen = "127.0.0.1:8765"

// CommandDefaults declares operational defaults without making them TOML keys.
// Each caller gets its own map so command construction cannot change defaults
// used by a later invocation.
func CommandDefaults() map[string]string {
	return map[string]string{
		"by":     "category",
		"color":  "auto",
		"limit":  strconv.Itoa(DefaultRecordLimit),
		"listen": DefaultListen,
		"month":  DefaultMonth,
	}
}
