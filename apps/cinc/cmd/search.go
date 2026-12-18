package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	cinc "github.com/cinc-project/cinc-api"
	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/printer"
)

// newSearchCmd builds the global `cinc search <index> <query>` command. It is
// a verb-first global utility (not `cinc node search`): the index selects what
// to search — node, role, environment, client, or any data bag name.
func newSearchCmd() *cobra.Command {
	var (
		attrs   []string
		idOnly  bool
		rowsCap int
		start   int
	)
	cmd := &cobra.Command{
		Use:   "search <index> <query>",
		Short: "Search the Cinc Server",
		Example: `Search an index: node, role, environment, client, or a data bag name.
cinc search node 'role:web'`,
		Long: "Search the Cinc Server's index for objects matching a Solr/Lucene query.\n\n" +
			"The index is one of node, role, environment, client, or a data bag name.\n" +
			"By default matches render as an aligned table; -a projects specific\n" +
			"attributes into columns, -i prints just the names, and --format json\n" +
			"emits the full result.\n\n" +
			"Like knife search and grep, it exits 1 when nothing matches, so you can\n" +
			"use it in a shell condition. --format json still prints the empty result.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			index, query := args[0], args[1]
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			if rowsCap < 0 {
				return fmt.Errorf("--rows can't be negative (got %d). Pass a page size, or leave it off to get every match", rowsCap)
			}
			if start < 0 {
				return fmt.Errorf("--start can't be negative (got %d). It's the offset of the first match to return, starting at 0", start)
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}

			var opts []cinc.SearchOption
			if len(attrs) > 0 {
				// Always project name and id too, so a row stays identifiable
				// whichever of the two its index keys objects by.
				opts = append(opts, cinc.WithPartialPaths(append([]string{"name", "id"}, attrs...)...))
			}
			result, err := runSearch(cmd.Context(), c, index, query, rowsCap, start, opts)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			// No match exits 1, like knife search and grep, so a script can
			// write `if cinc search ...`. JSON still prints the empty
			// result; the table's message goes to stderr, so stdout stays
			// empty for a pipe.
			noMatch := len(result.Rows) == 0
			switch {
			case format == printer.FormatJSON:
				if err := printer.New(out, format).Value(result); err != nil {
					return err
				}
			case noMatch:
				if !idOnly {
					fmt.Fprintf(cmd.ErrOrStderr(), "No %s matched.\n", plural(indexNoun(index)))
				}
			case idOnly:
				return printer.New(out, format).List(searchIDs(index, result.Rows))
			default:
				renderSearchTable(out, index, attrs, result)
			}
			if noMatch {
				return errNoSearchMatch
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVarP(&attrs, "attribute", "a", nil, "return only this attribute (repeatable); the requested attributes become the columns")
	cmd.Flags().BoolVarP(&idOnly, "id-only", "i", false, "print only the matching object names/ids, one per line")
	cmd.Flags().IntVar(&rowsCap, "rows", 0, "maximum number of results to return (0 returns all matches)")
	cmd.Flags().IntVar(&start, "start", 0, "offset of the first result to return")
	return cmd
}

// errNoSearchMatch is the exit status of a search that matched nothing. The
// command has already said so, so no "Error:" line follows.
var errNoSearchMatch = fmt.Errorf("no search matches: %w", errAlreadyReported)

// runSearch fetches results. With an explicit --rows it returns that single
// page (reporting the server's total); otherwise it pages through every match
// from --start on, so the default output is never silently truncated.
//
// Each row is unwrapped (cinc.UnwrapSearchRow) to the object it describes: a
// partial row's projection rather than its {url, data} envelope, a data bag
// item rather than its Chef::DataBagItem wrapper. The envelopes are wire
// detail, so the table and --format json both work from the objects.
func runSearch(ctx context.Context, c *cinc.Client, index, query string, rowsCap, start int, opts []cinc.SearchOption) (*cinc.SearchResult, error) {
	opts = append([]cinc.SearchOption{cinc.WithStart(start)}, opts...)
	var res *cinc.SearchResult
	if rowsCap > 0 {
		page, _, err := c.Search.Query(ctx, index, query, append(opts, cinc.WithRows(rowsCap))...)
		if err != nil {
			return nil, err
		}
		res = page
	} else {
		all, err := c.Search.Collect(ctx, index, query, opts...)
		if err != nil {
			return nil, err
		}
		// Every match from start on was fetched, so start plus what came
		// back is the whole result set.
		res = &cinc.SearchResult{Total: start + len(all), Start: start, Rows: all}
	}
	if res.Rows == nil {
		// --format json must print "rows": [] for no matches, so scripts can
		// iterate it without a null check.
		res.Rows = []json.RawMessage{}
	}
	for i, row := range res.Rows {
		res.Rows[i] = cinc.UnwrapSearchRow(row)
	}
	return res, nil
}

// objectMap decodes an (unwrapped) search row into the map to read fields
// from, or an empty map when the row is not a JSON object.
func objectMap(raw json.RawMessage) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

// searchIDs returns the sorted identities of rows (see rowIdentity).
func searchIDs(index string, rows []json.RawMessage) []string {
	ids := make([]string, 0, len(rows))
	for _, raw := range rows {
		ids = append(ids, rowIdentity(index, objectMap(raw)))
	}
	slices.Sort(ids)
	return ids
}

// builtinIndex reports whether index is one of the server's own indexes,
// whose objects are keyed by name. Any other index is a data bag, whose
// items are keyed by id.
func builtinIndex(index string) bool {
	switch index {
	case "node", "role", "environment", "client":
		return true
	}
	return false
}

// rowIdentity returns the key an object is stored under: its name on the
// built-in indexes, its id in a data bag. A data bag item's "name" is just
// one of its own fields (a user's display name, say), so it never stands in
// for the id. Each falls back to the other when its own key is missing.
func rowIdentity(index string, obj map[string]any) string {
	first, second := "name", "id"
	if !builtinIndex(index) {
		first, second = "id", "name"
	}
	if v := cellString(obj[first]); v != "" {
		return v
	}
	return cellString(obj[second])
}

// searchColumn is one rendered column: a header and how to pull its cell.
type searchColumn struct {
	header string
	get    func(obj map[string]any) string
}

// renderSearchTable prints the aligned table and a count footer. The caller
// handles the no-match case.
func renderSearchTable(out interface{ Write([]byte) (int, error) }, index string, attrs []string, result *cinc.SearchResult) {
	columns := searchColumns(index, attrs)

	type line struct {
		id    string
		cells []string
	}
	lines := make([]line, 0, len(result.Rows))
	for _, raw := range result.Rows {
		obj := objectMap(raw)
		cells := make([]string, len(columns))
		for i, col := range columns {
			cells[i] = col.get(obj)
		}
		lines = append(lines, line{id: rowIdentity(index, obj), cells: cells})
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].id < lines[j].id })

	noun := indexNoun(index)

	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	headers := make([]string, len(columns))
	for i, col := range columns {
		headers[i] = col.header
	}
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, l := range lines {
		fmt.Fprintln(tw, strings.Join(l.cells, "\t"))
	}
	_ = tw.Flush()

	fmt.Fprintln(out)
	if shown := len(lines); shown < result.Total {
		fmt.Fprintf(out, "Showing %d of %d %s\n", shown, result.Total, plural(noun))
	} else {
		fmt.Fprintf(out, "%d %s matched\n", shown, nounCount(noun, shown))
	}
}

// searchColumns picks the columns for an index. With -a the columns are name
// plus the requested attributes; otherwise a curated set per known index.
func searchColumns(index string, attrs []string) []searchColumn {
	identity := func(o map[string]any) string { return rowIdentity(index, o) }
	if len(attrs) > 0 {
		header := "NAME"
		if !builtinIndex(index) {
			header = "ID"
		}
		cols := []searchColumn{{header: header, get: identity}}
		for _, a := range attrs {
			cols = append(cols, searchColumn{header: strings.ToUpper(a), get: func(o map[string]any) string { return cellString(o[a]) }})
		}
		return cols
	}

	name := searchColumn{header: "NAME", get: identity}
	switch index {
	case "node":
		return []searchColumn{
			name,
			{header: "ENVIRONMENT", get: func(o map[string]any) string { return cellString(o["chef_environment"]) }},
			{header: "PLATFORM", get: nodePlatform},
			{header: "RUN LIST", get: func(o map[string]any) string { return listCell(o["run_list"]) }},
		}
	case "role":
		return []searchColumn{
			name,
			{header: "DESCRIPTION", get: func(o map[string]any) string { return cellString(o["description"]) }},
			{header: "RUN LIST", get: func(o map[string]any) string { return listCell(o["run_list"]) }},
		}
	case "environment":
		return []searchColumn{
			name,
			{header: "DESCRIPTION", get: func(o map[string]any) string { return cellString(o["description"]) }},
			{header: "COOKBOOKS", get: func(o map[string]any) string { return mapCount(o["cookbook_versions"]) }},
		}
	case "client":
		return []searchColumn{
			name,
			{header: "VALIDATOR", get: func(o map[string]any) string { return boolCell(o["validator"]) }},
		}
	default:
		// Data bag items (and any unknown index) are arbitrary JSON keyed by
		// id; summarize the top-level keys.
		return []searchColumn{
			{header: "ID", get: identity},
			{header: "KEYS", get: itemKeys},
		}
	}
}

// nodePlatform renders "<platform> <version>" from a node's attributes, read
// with Chef precedence, or "-" when the node has not converged yet.
func nodePlatform(o map[string]any) string {
	attrs := func(level string) cinc.Attributes {
		m, _ := o[level].(map[string]any)
		return m
	}
	node := cinc.Node{Automatic: attrs("automatic"), Override: attrs("override"), Normal: attrs("normal"), Default: attrs("default")}
	platform := node.AttributeString("platform")
	if platform == "" {
		return "-"
	}
	if version := node.AttributeString("platform_version"); version != "" {
		return platform + " " + version
	}
	return platform
}

// itemKeys lists a data bag item's own top-level keys, leaving out the id and
// the server's bookkeeping.
func itemKeys(o map[string]any) string {
	keys := slices.Sorted(maps.Keys(cinc.DataBagItem(o).Content()))
	if len(keys) == 0 {
		return "-"
	}
	return strings.Join(keys, ", ")
}

// cellString renders a scalar attribute value for a table cell.
func cellString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%g", t)
	case []any:
		return listCell(t)
	case map[string]any:
		return mapCount(t)
	default:
		return fmt.Sprint(t)
	}
}

// listCell joins a run-list-style array into a comma-separated cell.
func listCell(v any) string {
	arr, ok := v.([]any)
	if !ok {
		return "-"
	}
	parts := make([]string, 0, len(arr))
	for _, e := range arr {
		parts = append(parts, cellString(e))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

// boolCell renders a boolean attribute, defaulting to false for absent values.
func boolCell(v any) string {
	if b, ok := v.(bool); ok && b {
		return "true"
	}
	return "false"
}

// mapCount renders the size of a map-valued attribute (e.g. cookbook count).
func mapCount(v any) string {
	if m, ok := v.(map[string]any); ok {
		return fmt.Sprintf("%d", len(m))
	}
	return "0"
}

// indexNoun maps a search index to a human noun for the footer.
func indexNoun(index string) string {
	if builtinIndex(index) {
		return index
	}
	return "result"
}

func plural(noun string) string { return noun + "s" }

// nounCount returns the singular noun for one match, plural otherwise.
func nounCount(noun string, n int) string {
	if n == 1 {
		return noun
	}
	return plural(noun)
}
