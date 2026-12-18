package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cinc "github.com/cinc-project/cinc-api"
)

// objectStoreServer is a tiny in-memory Chef Server for nodes, roles and
// environments: POST to a collection creates, GET/PUT/DELETE on an item read,
// replace and remove it. Like erchef, PUT answers with the stored object and
// POST with just the new object's URI.
func objectStoreServer(t *testing.T, seed map[string]map[string]any) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	store := map[string]map[string]any{}
	for k, v := range seed {
		store[k] = v
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/organizations/acme/")
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			var obj map[string]any
			_ = json.Unmarshal(body, &obj)
			name, _ := obj["name"].(string)
			store[path+"/"+name] = obj
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"uri": "http://x/" + path + "/" + name})
		case http.MethodGet, http.MethodPut, http.MethodDelete:
			obj, ok := store[path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":["not found"]}`))
				return
			}
			switch r.Method {
			case http.MethodPut:
				body, _ := io.ReadAll(r.Body)
				obj = map[string]any{}
				_ = json.Unmarshal(body, &obj)
				store[path] = obj
			case http.MethodDelete:
				delete(store, path)
			}
			_ = json.NewEncoder(w).Encode(obj)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Every mutating node, role and environment command honors --format json:
// it prints the object as the server now has it (just its name for a
// delete), not a sentence.
func TestMutatingCommandsHonorFormatJSON(t *testing.T) {
	dir := t.TempDir()
	file := func(name string, v any) string {
		b, _ := json.Marshal(v)
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	seed := func() map[string]map[string]any {
		return map[string]map[string]any{
			"nodes/web01":       {"name": "web01", "chef_environment": "_default", "run_list": []any{}, "json_class": "Chef::Node", "chef_type": "node"},
			"roles/web":         {"name": "web", "description": "old", "run_list": []any{}, "json_class": "Chef::Role", "chef_type": "role"},
			"environments/prod": {"name": "prod", "description": "old", "json_class": "Chef::Environment", "chef_type": "environment"},
		}
	}
	for _, tc := range []struct {
		args []string
		want map[string]any
	}{
		{[]string{"node", "create", "web02", "--environment", "prod"}, map[string]any{"name": "web02", "chef_environment": "prod"}},
		{[]string{"node", "edit", "web01", "--file", file("node.json", map[string]any{"name": "web01", "chef_environment": "staging"})}, map[string]any{"name": "web01", "chef_environment": "staging"}},
		{[]string{"node", "delete", "web01"}, map[string]any{"name": "web01"}},
		{[]string{"node", "environment-set", "web01", "prod"}, map[string]any{"name": "web01", "chef_environment": "prod"}},
		{[]string{"node", "environment-set", "web01", "_default"}, map[string]any{"name": "web01", "chef_environment": "_default"}},
		{[]string{"node", "policy-set", "web01", "prod", "base"}, map[string]any{"name": "web01", "policy_group": "prod", "policy_name": "base"}},
		{[]string{"role", "create", "db", "--description", "Databases"}, map[string]any{"name": "db", "description": "Databases"}},
		{[]string{"role", "edit", "web", "--file", file("role.json", map[string]any{"name": "web", "description": "new"})}, map[string]any{"name": "web", "description": "new"}},
		{[]string{"role", "delete", "web"}, map[string]any{"name": "web"}},
		{[]string{"environment", "create", "qa", "--description", "QA"}, map[string]any{"name": "qa", "description": "QA"}},
		{[]string{"environment", "edit", "prod", "--file", file("env.json", map[string]any{"name": "prod", "description": "new"})}, map[string]any{"name": "prod", "description": "new"}},
		{[]string{"environment", "delete", "prod"}, map[string]any{"name": "prod"}},
	} {
		t.Run(strings.Join(tc.args[:2], " "), func(t *testing.T) {
			srv := objectStoreServer(t, seed())
			root := newRootCmd()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&bytes.Buffer{})
			root.SetArgs(append(tc.args, "--format", "json", "--config", writeNodeConfig(t, srv.URL)))
			if err := root.Execute(); err != nil {
				t.Fatalf("cinc %v: %v", tc.args, err)
			}
			var got map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("cinc %v --format json printed %q, not a JSON object: %v", tc.args, out.String(), err)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("cinc %v: %s = %v, want %v (got %v)", tc.args, k, got[k], v, got)
				}
			}
		})
	}
}

// The interactive edits print the object too, changed or not.
func TestInteractiveEditsHonorFormatJSON(t *testing.T) {
	for _, changed := range []bool{true, false} {
		withStubNodeEditor(t, func(n *cinc.Node) (*cinc.Node, bool, error) {
			if !changed {
				return n, false, nil
			}
			edited := *n
			edited.Environment = "staging"
			return &edited, true, nil
		})
		srv := objectStoreServer(t, map[string]map[string]any{
			"nodes/web01": {"name": "web01", "chef_environment": "_default", "run_list": []any{}},
		})
		root := newRootCmd()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"node", "edit", "web01", "--format", "json", "--config", writeNodeConfig(t, srv.URL)})
		if err := root.Execute(); err != nil {
			t.Fatalf("node edit: %v", err)
		}
		var got cinc.Node
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("node edit --format json printed %q: %v", out.String(), err)
		}
		want := "_default"
		if changed {
			want = "staging"
		}
		if got.Name != "web01" || got.Environment != want {
			t.Errorf("changed=%v: printed %+v, want web01 in %s", changed, got, want)
		}
	}
}

// --format is checked before anything is sent.
func TestMutatingCommandsRejectBadFormatFirst(t *testing.T) {
	for _, args := range [][]string{
		{"node", "create", "web02"},
		{"node", "delete", "web01"},
		{"node", "environment-set", "web01", "prod"},
		{"role", "delete", "web"},
		{"environment", "create", "qa"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			t.Errorf("cinc %v --format yaml sent %s %s", args, r.Method, r.URL.Path)
		}))
		root := newRootCmd()
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		root.SetArgs(append(args, "--format", "yaml", "--config", writeNodeConfig(t, srv.URL)))
		if err := root.Execute(); err == nil {
			t.Errorf("cinc %v --format yaml succeeded", args)
		}
		srv.Close()
	}
}
