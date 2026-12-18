package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// searchServer serves /search/<index> for org "acme". It answers GET (and the
// POST used by partial search) with the supplied rows, honoring the rows/start
// query params so pagination tests can assert on a single page. recordPartial,
// if non-nil, captures the partial-projection POST body.
func searchServer(t *testing.T, index string, total int, rows []any, recordPartial *map[string][]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/organizations/acme/search/"+index, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && recordPartial != nil {
			_ = json.NewDecoder(r.Body).Decode(recordPartial)
		}
		start, _ := strconv.Atoi(r.URL.Query().Get("start"))
		page := rows[min(start, len(rows)):]
		if rstr := r.URL.Query().Get("rows"); rstr != "" {
			if n, _ := strconv.Atoi(rstr); n >= 0 && n < len(page) {
				page = page[:n]
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"total": total, "start": start, "rows": page})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func runSearchCmd(t *testing.T, serverURL string, args ...string) (string, error) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "credentials")
	cfg := fmt.Sprintf(`[default]
cinc_server_url = "%s/organizations/acme"
client_name     = "tim"
client_key      = %q
`, serverURL, writeTestKey(t))
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs(append([]string{"search"}, append(args, "--config", cfgPath)...))
	err := root.Execute()
	return buf.String(), err
}

func TestSearchNodeDefaultTable(t *testing.T) {
	rows := []any{
		map[string]any{
			"name": "web01", "chef_environment": "prod",
			"run_list":  []string{"recipe[web]", "recipe[base]"},
			"automatic": map[string]any{"platform": "ubuntu", "platform_version": "22.04"},
		},
		map[string]any{
			"name": "db01", "chef_environment": "staging",
			"run_list": []string{"role[database]"},
		},
	}
	srv := searchServer(t, "node", 2, rows, nil)

	out, err := runSearchCmd(t, srv.URL, "node", "*:*")
	if err != nil {
		t.Fatalf("cinc search node: %v\n%s", err, out)
	}
	for _, want := range []string{"NAME", "ENVIRONMENT", "PLATFORM", "RUN LIST", "web01", "db01", "ubuntu 22.04", "recipe[web], recipe[base]", "role[database]"} {
		if !strings.Contains(out, want) {
			t.Errorf("table missing %q:\n%s", want, out)
		}
	}
	// db01 has no automatic platform -> "-"; sorted so db01 precedes web01.
	if strings.Index(out, "db01") > strings.Index(out, "web01") {
		t.Errorf("rows not sorted by name:\n%s", out)
	}
	if !strings.Contains(out, "2 nodes matched") {
		t.Errorf("missing count footer:\n%s", out)
	}
}

func TestSearchIDOnly(t *testing.T) {
	rows := []any{
		map[string]any{"name": "web01"},
		map[string]any{"name": "db01"},
	}
	srv := searchServer(t, "node", 2, rows, nil)

	out, err := runSearchCmd(t, srv.URL, "node", "*:*", "-i")
	if err != nil {
		t.Fatalf("cinc search -i: %v\n%s", err, out)
	}
	if out != "db01\nweb01\n" {
		t.Errorf("id-only output = %q, want sorted bare names", out)
	}
}

func TestSearchPartialAttributesBecomeColumns(t *testing.T) {
	var gotPartial map[string][]string
	rows := []any{
		map[string]any{"url": "https://x/nodes/web01", "data": map[string]any{"name": "web01", "ipaddress": "10.0.0.5", "fqdn": "web01.example.com"}},
	}
	srv := searchServer(t, "node", 1, rows, &gotPartial)

	out, err := runSearchCmd(t, srv.URL, "node", "*:*", "-a", "ipaddress", "-a", "fqdn")
	if err != nil {
		t.Fatalf("cinc search -a: %v\n%s", err, out)
	}
	if _, ok := gotPartial["ipaddress"]; !ok {
		t.Errorf("partial projection missing ipaddress: %v", gotPartial)
	}
	if _, ok := gotPartial["name"]; !ok {
		t.Errorf("partial projection should always include name: %v", gotPartial)
	}
	for _, want := range []string{"NAME", "IPADDRESS", "FQDN", "web01", "10.0.0.5", "web01.example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("partial table missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ENVIRONMENT") {
		t.Errorf("partial search should not show default columns:\n%s", out)
	}
}

func TestSearchJSONFormat(t *testing.T) {
	rows := []any{
		map[string]any{"name": "web01", "chef_environment": "prod"},
	}
	srv := searchServer(t, "node", 1, rows, nil)

	out, err := runSearchCmd(t, srv.URL, "node", "name:web01", "--format", "json")
	if err != nil {
		t.Fatalf("cinc search --format json: %v\n%s", err, out)
	}
	var got struct {
		Total int               `json:"total"`
		Rows  []json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("json output not valid: %v\n%s", err, out)
	}
	if got.Total != 1 || len(got.Rows) != 1 {
		t.Errorf("json result = %+v, want total=1 with one row", got)
	}
}

func TestSearchPaginationSinglePage(t *testing.T) {
	rows := []any{
		map[string]any{"name": "a"}, map[string]any{"name": "b"}, map[string]any{"name": "c"},
	}
	srv := searchServer(t, "node", 3, rows, nil)

	out, err := runSearchCmd(t, srv.URL, "node", "*:*", "--rows", "1", "-i")
	if err != nil {
		t.Fatalf("cinc search --rows: %v\n%s", err, out)
	}
	if out != "a\n" {
		t.Errorf("--rows 1 -i output = %q, want only the first row", out)
	}
}

// TestSearchRejectsNegativePaging checks that a negative --rows or --start is
// refused before any request: --rows -1 used to read as "every match" and
// --start -1 went to the server as is.
func TestSearchRejectsNegativePaging(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("search made a request (%s %s) despite a negative paging flag", r.Method, r.URL)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	for _, args := range [][]string{{"--rows", "-1"}, {"--start", "-1"}, {"--rows", "5", "--start", "-3"}} {
		out, err := runSearchCmd(t, srv.URL, append([]string{"node", "*:*"}, args...)...)
		if err == nil {
			t.Errorf("cinc search %v succeeded, want an error:\n%s", args, out)
			continue
		}
		flag := args[len(args)-2]
		if !strings.Contains(err.Error(), flag) || !strings.Contains(err.Error(), "can't be negative") {
			t.Errorf("cinc search %v error = %q, want it to say %s can't be negative", args, err, flag)
		}
	}
}

// TestSearchStartWithoutRowsReturnsEveryRemainingMatch covers --start on its
// own: --rows defaults to 0 ("return all matches"), so an offset must still
// page through the rest of the result set rather than stop after the first
// page the server hands back.
func TestSearchStartWithoutRowsReturnsEveryRemainingMatch(t *testing.T) {
	rows := []any{
		map[string]any{"name": "a"}, map[string]any{"name": "b"}, map[string]any{"name": "c"},
		map[string]any{"name": "d"}, map[string]any{"name": "e"},
	}
	// Like erchef, the server answers up to the rows asked for from start.
	mux := http.NewServeMux()
	mux.HandleFunc("/organizations/acme/search/node", func(w http.ResponseWriter, r *http.Request) {
		start, _ := strconv.Atoi(r.URL.Query().Get("start"))
		pageSize, _ := strconv.Atoi(r.URL.Query().Get("rows"))
		page := rows[min(start, len(rows)):]
		page = page[:min(pageSize, len(page))]
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"total": len(rows), "start": start, "rows": page})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	out, err := runSearchCmd(t, srv.URL, "node", "*:*", "--start", "1", "--format", "json")
	if err != nil {
		t.Fatalf("cinc search --start: %v\n%s", err, out)
	}
	var got struct {
		Total int `json:"total"`
		Start int `json:"start"`
		Rows  []struct {
			Name string `json:"name"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("json output not valid: %v\n%s", err, out)
	}
	var names []string
	for _, r := range got.Rows {
		names = append(names, r.Name)
	}
	if strings.Join(names, ",") != "b,c,d,e" {
		t.Errorf("--start 1 rows = %v, want b,c,d,e", names)
	}
	if got.Total != 5 || got.Start != 1 {
		t.Errorf("total/start = %d/%d, want 5/1", got.Total, got.Start)
	}
}

// runSearchCmdSplit is runSearchCmd with stdout and stderr kept apart.
func runSearchCmdSplit(t *testing.T, serverURL string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "credentials")
	cfg := fmt.Sprintf(`[default]
cinc_server_url = "%s/organizations/acme"
client_name     = "tim"
client_key      = %q
`, serverURL, writeTestKey(t))
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	root := newRootCmd()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"search"}, append(args, "--config", cfgPath)...))
	err = executeRoot(root)
	return out.String(), errOut.String(), err
}

// No match exits non-zero, like knife search and grep, so a script can test
// `if cinc search ...`. The human message goes to stderr, with no second
// generic "Error:" line, and stdout stays empty.
func TestSearchNoMatchExitsNonZero(t *testing.T) {
	srv := searchServer(t, "node", 0, []any{}, nil)

	for _, extra := range [][]string{nil, {"-i"}} {
		args := append([]string{"node", "name:nope"}, extra...)
		stdout, stderr, err := runSearchCmdSplit(t, srv.URL, args...)
		if err == nil {
			t.Fatalf("cinc search %v with no match succeeded; want a non-zero exit", extra)
		}
		if !errors.Is(err, errAlreadyReported) {
			t.Errorf("cinc search %v: err = %v, want errAlreadyReported", extra, err)
		}
		if stdout != "" {
			t.Errorf("cinc search %v: stdout = %q, want nothing", extra, stdout)
		}
		if strings.Contains(stderr, "Error:") {
			t.Errorf("cinc search %v: stderr has a generic error line: %q", extra, stderr)
		}
		if extra == nil && stderr != "No nodes matched.\n" {
			t.Errorf("cinc search: stderr = %q, want the no-match message", stderr)
		}
	}
}

// TestSearchEmptyJSONRowsIsAnArray checks that --format json still prints
// the empty result, "rows": [] and never null, whether or not --rows pages
// the result, and exits non-zero.
func TestSearchEmptyJSONRowsIsAnArray(t *testing.T) {
	srv := searchServer(t, "node", 0, []any{}, nil)

	for _, extra := range [][]string{nil, {"--rows", "5"}, {"--start", "2"}} {
		args := append([]string{"node", "name:nope", "--format", "json"}, extra...)
		out, stderr, err := runSearchCmdSplit(t, srv.URL, args...)
		if !errors.Is(err, errAlreadyReported) {
			t.Fatalf("cinc search %v: err = %v, want a silent non-zero exit\n%s", extra, err, stderr)
		}
		if stderr != "" {
			t.Errorf("cinc search %v: stderr = %q, want nothing", extra, stderr)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("json output not valid: %v\n%s", err, out)
		}
		if string(got["rows"]) != "[]" {
			t.Errorf("cinc search %v: rows = %s, want []", extra, got["rows"])
		}
	}
}

func TestSearchRoleColumns(t *testing.T) {
	rows := []any{
		map[string]any{"name": "web", "description": "Web tier", "run_list": []string{"recipe[apache]"}},
	}
	srv := searchServer(t, "role", 1, rows, nil)

	out, err := runSearchCmd(t, srv.URL, "role", "*:*")
	if err != nil {
		t.Fatalf("cinc search role: %v\n%s", err, out)
	}
	for _, want := range []string{"NAME", "DESCRIPTION", "RUN LIST", "web", "Web tier", "recipe[apache]"} {
		if !strings.Contains(out, want) {
			t.Errorf("role table missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "1 role matched") {
		t.Errorf("role footer should be singular:\n%s", out)
	}
}

// wrappedItem is a data bag item as erchef returns it from a full search:
// named data_bag_item_<bag>_<id>, with the item itself under raw_data.
func wrappedItem(bag string, item map[string]any) map[string]any {
	return map[string]any{
		"name":       fmt.Sprintf("data_bag_item_%s_%s", bag, item["id"]),
		"json_class": "Chef::DataBagItem",
		"chef_type":  "data_bag_item",
		"data_bag":   bag,
		"raw_data":   item,
	}
}

func TestSearchDataBagIDOnlyUnwrapsItems(t *testing.T) {
	rows := []any{
		wrappedItem("users", map[string]any{"id": "bob", "shell": "bash"}),
		wrappedItem("users", map[string]any{"id": "alice", "shell": "zsh"}),
	}
	srv := searchServer(t, "users", 2, rows, nil)

	out, err := runSearchCmd(t, srv.URL, "users", "*:*", "-i")
	if err != nil {
		t.Fatalf("cinc search users -i: %v\n%s", err, out)
	}
	if out != "alice\nbob\n" {
		t.Errorf("id-only output = %q, want the item ids", out)
	}
}

func TestSearchDataBagTableShowsItemKeys(t *testing.T) {
	rows := []any{
		wrappedItem("users", map[string]any{"id": "alice", "role": "admin", "shell": "zsh"}),
	}
	srv := searchServer(t, "users", 1, rows, nil)

	out, err := runSearchCmd(t, srv.URL, "users", "*:*")
	if err != nil {
		t.Fatalf("cinc search users: %v\n%s", err, out)
	}
	for _, want := range []string{"ID", "KEYS", "alice", "role, shell", "1 result matched"} {
		if !strings.Contains(out, want) {
			t.Errorf("data bag table missing %q:\n%s", want, out)
		}
	}
	for _, wrapper := range []string{"data_bag_item_", "raw_data", "json_class"} {
		if strings.Contains(out, wrapper) {
			t.Errorf("data bag table shows the search wrapper (%s) rather than the item:\n%s", wrapper, out)
		}
	}
}

// TestSearchPartialProjectsNameAndID checks that -a always asks for name and
// id alongside the requested attributes, so every row stays identifiable
// whatever the index keys its objects by.
func TestSearchPartialProjectsNameAndID(t *testing.T) {
	var gotPartial map[string][]string
	srv := searchServer(t, "node", 1, []any{map[string]any{"name": "web01"}}, &gotPartial)

	if out, err := runSearchCmd(t, srv.URL, "node", "*:*", "-a", "kernel.release"); err != nil {
		t.Fatalf("cinc search -a: %v\n%s", err, out)
	}
	want := map[string][]string{"name": {"name"}, "id": {"id"}, "kernel.release": {"kernel", "release"}}
	if fmt.Sprint(gotPartial) != fmt.Sprint(want) {
		t.Errorf("partial projection = %v, want %v", gotPartial, want)
	}
}

// TestSearchJSONUnwrapsRows checks that --format json emits the objects the
// table shows: a partial row's projection rather than its {url, data}
// envelope, and a data bag item rather than its Chef::DataBagItem wrapper.
func TestSearchJSONUnwrapsRows(t *testing.T) {
	for _, tc := range []struct {
		name  string
		index string
		row   any
		args  []string
		want  string
	}{
		{"partial row", "node",
			map[string]any{"url": "https://x/nodes/web01", "data": map[string]any{"name": "web01", "fqdn": "web01.test"}},
			[]string{"-a", "fqdn"}, `{"fqdn":"web01.test","name":"web01"}`},
		{"data bag item", "users",
			wrappedItem("users", map[string]any{"id": "alice", "shell": "zsh"}),
			nil, `{"id":"alice","shell":"zsh"}`},
		{"full node", "node",
			map[string]any{"name": "web01", "chef_environment": "prod"},
			nil, `{"chef_environment":"prod","name":"web01"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := searchServer(t, tc.index, 1, []any{tc.row}, nil)
			out, err := runSearchCmd(t, srv.URL, append([]string{tc.index, "*:*", "--format", "json"}, tc.args...)...)
			if err != nil {
				t.Fatalf("cinc search --format json: %v\n%s", err, out)
			}
			var got struct {
				Rows []map[string]any `json:"rows"`
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("json output not valid: %v\n%s", err, out)
			}
			if len(got.Rows) != 1 {
				t.Fatalf("rows = %v, want one", got.Rows)
			}
			if row, _ := json.Marshal(got.Rows[0]); string(row) != tc.want {
				t.Errorf("row = %s, want %s", row, tc.want)
			}
		})
	}
}

// TestSearchNodePlatformFollowsAttributePrecedence checks the PLATFORM
// column reads the node's merged attributes, not just automatic.
func TestSearchNodePlatformFollowsAttributePrecedence(t *testing.T) {
	rows := []any{
		map[string]any{"name": "web01", "override": map[string]any{"platform": "debian", "platform_version": "12"}},
	}
	srv := searchServer(t, "node", 1, rows, nil)
	out, err := runSearchCmd(t, srv.URL, "node", "*:*")
	if err != nil {
		t.Fatalf("cinc search node: %v\n%s", err, out)
	}
	if !strings.Contains(out, "debian 12") {
		t.Errorf("table missing the override platform:\n%s", out)
	}
}

// A data bag item is keyed by its id. An item that also has a "name" field
// (a user's display name, say) must still be listed by id, in -i, the table
// and -a output alike.
func TestSearchDataBagItemNamedByID(t *testing.T) {
	rows := []any{
		wrappedItem("users", map[string]any{"id": "alice", "name": "Alice Smith", "shell": "zsh"}),
	}
	srv := searchServer(t, "users", 1, rows, nil)

	for _, args := range [][]string{
		{"users", "*:*", "-i"},
		{"users", "*:*"},
		{"users", "*:*", "-a", "shell"},
	} {
		out, err := runSearchCmd(t, srv.URL, args...)
		if err != nil {
			t.Fatalf("cinc search %v: %v\n%s", args, err, out)
		}
		if !strings.Contains(out, "alice") {
			t.Errorf("cinc search %v: item id missing:\n%s", args, out)
		}
		if args[len(args)-1] == "-i" && out != "alice\n" {
			t.Errorf("cinc search %v = %q, want the item id", args, out)
		}
		if strings.Contains(out, "Alice Smith") {
			t.Errorf("cinc search %v shows the name field where the id belongs:\n%s", args, out)
		}
	}
}

// A node with an "id" attribute is still listed by name.
func TestSearchNodeNamedByName(t *testing.T) {
	rows := []any{map[string]any{"name": "web01", "id": "something-else"}}
	srv := searchServer(t, "node", 1, rows, nil)
	out, err := runSearchCmd(t, srv.URL, "node", "*:*", "-i")
	if err != nil {
		t.Fatalf("cinc search node -i: %v\n%s", err, out)
	}
	if out != "web01\n" {
		t.Errorf("node -i = %q, want web01", out)
	}
}
