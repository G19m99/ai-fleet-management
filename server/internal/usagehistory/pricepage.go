package usagehistory

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// minConfirmedPrices is how many built-in prices a pricing page must
// reproduce exactly before anything else on it is believed.
const minConfirmedPrices = 3

var (
	pageModelRE = regexp.MustCompile(`(?i)^claude\s+(opus|sonnet|haiku|fable|mythos)\s+(\d{1,2})(?:\.(\d{1,2}))?\b`)
	pageTierRE  = regexp.MustCompile(`(?i)prompts\s+(up to|over)\s+([\d,]+)\s+tokens`)
	pageUSDRE   = regexp.MustCompile(`\$\s*(\d[\d,]*(?:\.\d+)?)`)
	pageRuleRE  = regexp.MustCompile(`^:?-+:?$`)
)

// markdownTable is one pipe table and the heading it sits under.
type markdownTable struct {
	heading string
	header  []string
	rows    [][]string
}

// markdownTables returns the pipe tables of a markdown document. Headings and
// header cells are lowercased; alignment rows are dropped.
func markdownTables(md []byte) []markdownTable {
	var tables []markdownTable
	heading, inTable := "", false
	for _, line := range strings.Split(string(md), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			inTable = false
			if strings.HasPrefix(line, "#") {
				heading = strings.ToLower(strings.TrimSpace(strings.TrimLeft(line, "#")))
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		rule := true
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
			rule = rule && pageRuleRE.MatchString(cells[i])
		}
		switch {
		case !inTable:
			for i := range cells {
				cells[i] = strings.ToLower(cells[i])
			}
			tables = append(tables, markdownTable{heading: heading, header: cells})
			inTable = true
		case !rule:
			last := &tables[len(tables)-1]
			last.rows = append(last.rows, cells)
		}
	}
	return tables
}

// column returns the index of the first header cell containing part, or -1.
func (t markdownTable) column(part string) int {
	for i, cell := range t.header {
		if strings.Contains(cell, part) {
			return i
		}
	}
	return -1
}

// pageModelID turns a table cell such as "Claude Fable 5.2 ([note](url))"
// into "claude-fable-5-2" and returns the note after the name. A name with
// more words after the version is some other product and is refused.
func pageModelID(cell string) (id, rest string, ok bool) {
	m := pageModelRE.FindStringSubmatch(cell)
	if m == nil {
		return "", "", false
	}
	rest = strings.TrimSpace(cell[len(m[0]):])
	if rest != "" && !strings.HasPrefix(rest, "(") {
		return "", "", false
	}
	id = "claude-" + strings.ToLower(m[1]) + "-" + m[2]
	if m[3] != "" {
		id += "-" + m[3]
	}
	return id, rest, true
}

// pageUSD reads the dollar amount of a "$0.20 / MTok" cell. Cells in any
// other unit are refused.
func pageUSD(cell string) (float64, bool) {
	if !strings.Contains(cell, "MTok") {
		return 0, false
	}
	m := pageUSDRE.FindStringSubmatch(cell)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
	return v, err == nil
}

// plausible reports whether a price has the shape every Claude price has:
// cache reads cost less than input, cache writes at least input, and output
// more than input.
func (p Price) plausible() bool {
	return p.CacheRead > 0 && p.CacheRead < p.Input &&
		p.Input <= p.CacheWrite5m && p.CacheWrite5m <= p.CacheWrite1h &&
		p.Input < p.Output && p.Output <= 10_000
}

// parsePricingPage reads model prices from Anthropic's pricing page
// (markdown). Rows that do not look like a price are skipped. The page as a
// whole is refused unless it reproduces prices the built-in table already
// has, so a changed layout cannot teach wrong prices.
func parsePricingPage(md []byte) (map[string]modelPrice, error) {
	out := map[string]modelPrice{}
	found := false
	tables := markdownTables(md)
	for _, table := range tables {
		model, in, w5, w1, read, output := table.column("model"), table.column("base input"),
			table.column("5m"), table.column("1h"), table.column("cache hit"), table.column("output")
		if model < 0 || in < 0 || w5 < 0 || w1 < 0 || read < 0 || output < 0 {
			continue
		}
		found = true
		for _, row := range table.rows {
			if len(row) != len(table.header) {
				continue
			}
			id, rest, ok := pageModelID(row[model])
			if !ok {
				continue
			}
			var p Price
			complete := true
			for _, cell := range []struct {
				col int
				dst *float64
			}{{in, &p.Input}, {w5, &p.CacheWrite5m}, {w1, &p.CacheWrite1h}, {read, &p.CacheRead}, {output, &p.Output}} {
				v, okCell := pageUSD(row[cell.col])
				*cell.dst = v
				complete = complete && okCell
			}
			if !complete || !p.plausible() {
				continue
			}
			mp := out[id]
			mp.fast = 1
			if tier := pageTierRE.FindStringSubmatch(rest); tier != nil && strings.EqualFold(tier[1], "over") {
				threshold, err := strconv.ParseInt(strings.ReplaceAll(tier[2], ",", ""), 10, 64)
				if err != nil || threshold <= 0 {
					continue
				}
				mp.Threshold, mp.Above = threshold, p
			} else {
				mp.Base = p
			}
			out[id] = mp
		}
	}
	if !found {
		return nil, errors.New("pricing page: model price table not found")
	}
	for id, mp := range out {
		// A higher-tier row without its base row is not a usable price.
		if mp.Base == (Price{}) {
			delete(out, id)
		}
	}

	for _, table := range tables {
		model, in := table.column("model"), table.column("input")
		if !strings.Contains(table.heading, "fast mode") || model < 0 || in < 0 {
			continue
		}
		for _, row := range table.rows {
			if len(row) != len(table.header) {
				continue
			}
			id, _, ok := pageModelID(row[model])
			mp, known := out[id]
			fastInput, okUSD := pageUSD(row[in])
			if !ok || !known || !okUSD {
				continue
			}
			if mult := fastInput / mp.Base.Input; mult > 1 && mult <= 10 {
				mp.fast = mult
				out[id] = mp
			}
		}
	}

	confirmed, contradicted := 0, 0
	for id, want := range prices {
		if mp, ok := out[id]; ok {
			if mp.tieredPrice == want {
				confirmed++
			} else {
				contradicted++
			}
		}
	}
	if confirmed < minConfirmedPrices || contradicted > confirmed {
		return nil, fmt.Errorf("pricing page: not trusted, it confirms %d known prices and contradicts %d", confirmed, contradicted)
	}
	return out, nil
}
