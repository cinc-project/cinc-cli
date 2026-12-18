package cmd

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	cinc "github.com/cinc-project/cinc-api"
)

func TestNodeTagAddStoresTagsUnderNormal(t *testing.T) {
	var gotPut cinc.Node
	current := cinc.Node{Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"tags": []any{"prod"}}}
	srv := nodeItemServer(t, "web01", current, &gotPut)

	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	// "prod" already present must not duplicate; new tags appended.
	root.SetArgs([]string{"node", "tag", "add", "web01", "prod,web", "canary", "--config", writeNodeConfig(t, srv.URL)})

	if err := root.Execute(); err != nil {
		t.Fatalf("node tag add: %v", err)
	}
	got := gotPut.Tags()
	want := []string{"prod", "web", "canary"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("PUT normal.tags = %v, want %v", got, want)
	}
}

func TestNodeTagAddInitializesNormalWhenAbsent(t *testing.T) {
	var gotPut cinc.Node
	current := cinc.Node{Name: "web01", RunList: []string{}}
	srv := nodeItemServer(t, "web01", current, &gotPut)

	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"node", "tag", "add", "web01", "first", "--config", writeNodeConfig(t, srv.URL)})

	if err := root.Execute(); err != nil {
		t.Fatalf("node tag add (no normal): %v", err)
	}
	if got := gotPut.Tags(); len(got) != 1 || got[0] != "first" {
		t.Errorf("PUT normal.tags = %v, want [first]", got)
	}
}

func TestNodeTagRemoveDropsTags(t *testing.T) {
	var gotPut cinc.Node
	current := cinc.Node{Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"tags": []any{"prod", "web", "canary"}}}
	srv := nodeItemServer(t, "web01", current, &gotPut)

	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"node", "tag", "remove", "web01", "web", "--config", writeNodeConfig(t, srv.URL)})

	if err := root.Execute(); err != nil {
		t.Fatalf("node tag remove: %v", err)
	}
	got := gotPut.Tags()
	want := []string{"prod", "canary"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("PUT normal.tags = %v, want %v", got, want)
	}
}

func TestNodeTagSetReplacesAllTags(t *testing.T) {
	var gotPut cinc.Node
	current := cinc.Node{Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"tags": []any{"old1", "old2"}}}
	srv := nodeItemServer(t, "web01", current, &gotPut)

	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"node", "tag", "set", "web01", "fresh,only", "--config", writeNodeConfig(t, srv.URL)})

	if err := root.Execute(); err != nil {
		t.Fatalf("node tag set: %v", err)
	}
	got := gotPut.Tags()
	want := []string{"fresh", "only"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("PUT normal.tags = %v, want %v (set must replace, not merge)", got, want)
	}
}

func TestNodeTagListReadsTagsWithoutPut(t *testing.T) {
	var gotPut cinc.Node
	current := cinc.Node{Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"tags": []any{"prod", "web"}}}
	srv := nodeItemServer(t, "web01", current, &gotPut)

	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"node", "tag", "list", "web01", "--config", writeNodeConfig(t, srv.URL)})

	if err := root.Execute(); err != nil {
		t.Fatalf("node tag list: %v", err)
	}
	// list must not PUT — gotPut stays zero-valued.
	if gotPut.Name != "" {
		t.Errorf("tag list issued a PUT (gotPut=%+v); it must be read-only", gotPut)
	}
	out := buf.String()
	if !strings.Contains(out, "prod") || !strings.Contains(out, "web") {
		t.Errorf("tag list output = %q, want both tags", out)
	}
}

func TestNodeTagListJSONFormatEmitsArray(t *testing.T) {
	var gotPut cinc.Node
	current := cinc.Node{Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"tags": []any{"prod"}}}
	srv := nodeItemServer(t, "web01", current, &gotPut)

	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"node", "tag", "list", "web01", "--format", "json", "--config", writeNodeConfig(t, srv.URL)})

	if err := root.Execute(); err != nil {
		t.Fatalf("node tag list --format json: %v", err)
	}
	var got []string
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("output is not a JSON array: %v\n%s", err, buf.String())
	}
	if !slices.Equal(got, []string{"prod"}) {
		t.Errorf("json output = %v, want [prod]", got)
	}
}

// TestNodeTagUnchangedSkipsPut checks that adding a tag the node already has
// sends no PUT and says so.
func TestNodeTagUnchangedSkipsPut(t *testing.T) {
	srv, puts := nodeModifyServer(t, cinc.Node{Name: "web01", Normal: cinc.Attributes{"tags": []any{"prod"}}}, nil)
	out, err := runNodeCmd(t, srv.URL, "tag", "add", "web01", "prod")
	if err != nil {
		t.Fatalf("node tag add: %v\n%s", err, out)
	}
	if len(*puts) != 0 {
		t.Errorf("sent %d PUT(s), want none", len(*puts))
	}
	if want := "Node \"web01\" already has those tags, so there's nothing to change: prod\n"; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

// TestNodeTagReportsServerState checks the reported tags are the ones the
// server answered with.
func TestNodeTagReportsServerState(t *testing.T) {
	srv, _ := nodeModifyServer(t, cinc.Node{Name: "web01"}, func(n cinc.Node) cinc.Node {
		n.AddTags("server-side")
		return n
	})
	out, err := runNodeCmd(t, srv.URL, "tag", "add", "web01", "prod")
	if err != nil {
		t.Fatalf("node tag add: %v\n%s", err, out)
	}
	if want := "Node \"web01\" tags are now: prod, server-side\n"; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

// Removing a tag the node doesn't have must send no PUT, even when the node
// has no normal.tags at all: nodes have no optimistic locking, so a needless
// full-node save can overwrite a concurrent chef-client run.
func TestNodeTagRemoveAbsentTagSendsNoPut(t *testing.T) {
	for name, current := range map[string]cinc.Node{
		"no normal":      {Name: "web01", RunList: []string{}},
		"no tags":        {Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"role": "web"}},
		"other tags":     {Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"tags": []any{"prod"}}},
		"null tags":      {Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"tags": nil}},
		"empty tag list": {Name: "web01", RunList: []string{}, Normal: cinc.Attributes{"tags": []any{}}},
	} {
		t.Run(name, func(t *testing.T) {
			var gotPut cinc.Node
			srv := nodeItemServer(t, "web01", current, &gotPut)

			root := newRootCmd()
			var buf bytes.Buffer
			root.SetOut(&buf)
			root.SetArgs([]string{"node", "tag", "remove", "web01", "ghost", "--config", writeNodeConfig(t, srv.URL)})
			if err := root.Execute(); err != nil {
				t.Fatalf("node tag remove: %v", err)
			}
			if gotPut.Name != "" {
				t.Errorf("removing an absent tag sent a PUT: %+v", gotPut)
			}
			if !strings.Contains(buf.String(), "nothing to change") {
				t.Errorf("output = %q, want it to say there's nothing to change", buf.String())
			}
		})
	}
}
