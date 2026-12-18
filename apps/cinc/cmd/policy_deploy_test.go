package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cinc "github.com/cinc-project/cinc-api"
)

// writePolicyLockFixture creates a lock dir holding a path-sourced cookbook and
// a Policyfile.lock.json that pins it, returning the lock file path. The lock
// pins the cookbook's real identifiers, as a push checks them against its
// files.
func writePolicyLockFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cb := filepath.Join(dir, "cookbooks", "base", "recipes")
	if err := os.MkdirAll(cb, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cookbooks", "base", "metadata.rb"), []byte("name 'base'\nversion '1.0.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cb, "default.rb"), []byte("log 'base'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := map[string]any{
		"name":        "appserver",
		"revision_id": "rev123",
		"run_list":    []string{"recipe[base::default]"},
		"cookbook_locks": map[string]any{
			"base": map[string]any{
				"version":        "1.0.0",
				"source_options": map[string]any{"path": "cookbooks/base"},
			},
		},
	}
	data, _ := json.MarshalIndent(lock, "", "  ")
	lockPath := filepath.Join(dir, "Policyfile.lock.json")
	if err := os.WriteFile(lockPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	repinLock(t, lockPath, filepath.Join(dir, "cookbooks", "base"))
	return lockPath
}

// baseCookbookIdentifier returns the identifier writePolicyLockFixture pins,
// so a test can register server routes for it before writing its fixture.
func baseCookbookIdentifier(t *testing.T) string {
	t.Helper()
	lockPath := writePolicyLockFixture(t)
	id, _ := cookbookIdentifiers(t, filepath.Join(filepath.Dir(lockPath), "cookbooks", "base"))
	return id
}

// cookbookIdentifiers returns the identifier and dotted decimal identifier of
// the cookbook in dir: what a lock must pin for a push to accept it.
func cookbookIdentifiers(t *testing.T, dir string) (identifier, dotted string) {
	t.Helper()
	cb, err := cinc.LocalCookbookFromDir(dir, "")
	if err != nil {
		t.Fatalf("load cookbook %s: %v", dir, err)
	}
	return cb.Identifiers()
}

// repinLock points the base cookbook's lock at lockPath at the cookbook in
// dir, for a fixture whose files changed, and returns the new identifier.
func repinLock(t *testing.T, lockPath, dir string) string {
	t.Helper()
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	var lock map[string]any
	if err := json.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	id, dotted := cookbookIdentifiers(t, dir)
	base := lock["cookbook_locks"].(map[string]any)["base"].(map[string]any)
	base["identifier"], base["dotted_decimal_identifier"] = id, dotted
	if data, err = json.MarshalIndent(lock, "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPolicyPushCommandEndToEnd(t *testing.T) {
	identifier := baseCookbookIdentifier(t)
	var uploadedArtifact, associated bool
	var associateBody []byte
	mux := http.NewServeMux()
	// PushRevision lists the server's artifacts first and uploads only the
	// identifiers it lacks; an empty listing means every cookbook is sent.
	mux.HandleFunc("/organizations/acme/cookbook_artifacts", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("/organizations/acme/sandboxes", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"sandbox_id":"sb","checksums":{}}`)
	})
	mux.HandleFunc("/organizations/acme/sandboxes/sb", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("/organizations/acme/cookbook_artifacts/base/"+identifier, func(w http.ResponseWriter, _ *http.Request) {
		uploadedArtifact = true
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("/organizations/acme/policy_groups/prod/policies/appserver", func(w http.ResponseWriter, r *http.Request) {
		associated = true
		associateBody, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"revision_id":"rev123","name":"appserver"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	lockPath := writePolicyLockFixture(t)
	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"policy", "push", "prod", lockPath, "--config", writeCreateConfig(t, srv.URL)})

	if err := root.Execute(); err != nil {
		t.Fatalf("cinc policy push: %v", err)
	}
	if !uploadedArtifact {
		t.Error("cookbook artifact was not uploaded")
	}
	if !associated {
		t.Fatal("revision was not associated with the policy group")
	}
	// The lock is sent verbatim (its dotted_decimal_identifier survives).
	if !strings.Contains(string(associateBody), "dotted_decimal_identifier") {
		t.Errorf("associate body missing lock fields: %s", associateBody)
	}
	if out := buf.String(); !strings.Contains(out, "Pushed policy \"appserver\"") || !strings.Contains(out, "group \"prod\"") {
		t.Errorf("output = %q", out)
	}
}

// TestPolicyPushUploadsUnderLockName covers a cookbook whose directory name is
// not its cookbook name (a cache entry, or a path source like
// cookbooks/base-cookbook) and whose metadata.rb names it with a non-literal
// that cinc-api's static parser can't read. The artifact must still land
// under the name the lock records.
func TestPolicyPushUploadsUnderLockName(t *testing.T) {
	lockPath := writePolicyLockFixture(t)
	dir := filepath.Dir(lockPath)
	if err := os.Rename(filepath.Join(dir, "cookbooks", "base"), filepath.Join(dir, "cookbooks", "base-cookbook")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cookbooks", "base-cookbook", "metadata.rb"), []byte("name 'base'.dup\nversion '1.0.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath, bytes.ReplaceAll(data, []byte(`"cookbooks/base"`), []byte(`"cookbooks/base-cookbook"`)), 0o644); err != nil {
		t.Fatal(err)
	}
	// The new metadata.rb changes the cookbook's content, so pin it afresh.
	identifier := repinLock(t, lockPath, filepath.Join(dir, "cookbooks", "base-cookbook"))

	var uploadedArtifact bool
	mux := http.NewServeMux()
	mux.HandleFunc("/organizations/acme/cookbook_artifacts", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("/organizations/acme/sandboxes", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"sandbox_id":"sb","checksums":{}}`)
	})
	mux.HandleFunc("/organizations/acme/sandboxes/sb", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("/organizations/acme/cookbook_artifacts/base/"+identifier, func(w http.ResponseWriter, _ *http.Request) {
		uploadedArtifact = true
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("/organizations/acme/policy_groups/prod/policies/appserver", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"revision_id":"rev123","name":"appserver"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"policy", "push", "prod", lockPath, "--config", writeCreateConfig(t, srv.URL)})
	if err := root.Execute(); err != nil {
		t.Fatalf("cinc policy push: %v", err)
	}
	if !uploadedArtifact {
		t.Error("cookbook artifact was not uploaded under the lock's cookbook name")
	}
}

// TestPolicyPushReportsOnlyWhatItUploaded pushes a lock whose artifact the
// server already holds (a second push of one lock, to another group). The
// push uploads nothing, so the summary must not claim it uploaded the
// cookbook.
func TestPolicyPushReportsOnlyWhatItUploaded(t *testing.T) {
	identifier := baseCookbookIdentifier(t)
	var uploadedArtifact bool
	mux := http.NewServeMux()
	mux.HandleFunc("/organizations/acme/cookbook_artifacts", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"base":{"url":"u","versions":[{"identifier":"`+identifier+`","url":"u"}]}}`)
	})
	mux.HandleFunc("/organizations/acme/cookbook_artifacts/base/"+identifier, func(w http.ResponseWriter, _ *http.Request) {
		uploadedArtifact = true
		w.WriteHeader(http.StatusConflict)
	})
	mux.HandleFunc("/organizations/acme/policy_groups/prod/policies/appserver", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"revision_id":"rev123","name":"appserver"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	lockPath := writePolicyLockFixture(t)

	for _, tc := range []struct {
		format string
		want   string
	}{
		{"human", "Pushed policy \"appserver\" (revision rev123) to group \"prod\" with 1 cookbook(s) (0 uploaded, 1 already on the server)\n"},
		{"json", `"cookbooks_uploaded": 0`},
	} {
		t.Run(tc.format, func(t *testing.T) {
			root := newRootCmd()
			var buf bytes.Buffer
			root.SetOut(&buf)
			root.SetArgs([]string{"policy", "push", "prod", lockPath, "--format", tc.format, "--config", writeCreateConfig(t, srv.URL)})
			if err := root.Execute(); err != nil {
				t.Fatalf("cinc policy push: %v", err)
			}
			if !strings.Contains(buf.String(), tc.want) {
				t.Errorf("output = %q, want it to contain %q", buf.String(), tc.want)
			}
			if tc.format == "json" {
				var got struct {
					Cookbooks      int      `json:"cookbooks"`
					Uploaded       []string `json:"uploaded"`
					AlreadyPresent []string `json:"already_present"`
				}
				if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
					t.Fatalf("json output not valid JSON: %v\n%s", err, buf.String())
				}
				if got.Cookbooks != 1 || len(got.Uploaded) != 0 || !slices.Equal(got.AlreadyPresent, []string{"base"}) {
					t.Errorf("json output = %+v, want 1 cookbook, none uploaded, base already present", got)
				}
			}
		})
	}
	if uploadedArtifact {
		t.Error("the artifact the server already had was uploaded again")
	}
}

// TestPolicyPushSkipsFetchingCookbooksTheServerHas redeploys a lock whose
// artifact the server already holds, with the cookbook's source gone. Push
// must not fetch a cookbook it won't upload, so it succeeds without it.
func TestPolicyPushSkipsFetchingCookbooksTheServerHas(t *testing.T) {
	identifier := baseCookbookIdentifier(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/organizations/acme/cookbook_artifacts", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"base":{"url":"u","versions":[{"identifier":"`+identifier+`","url":"u"}]}}`)
	})
	mux.HandleFunc("/organizations/acme/policy_groups/prod/policies/appserver", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"revision_id":"rev123","name":"appserver"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	lockPath := writePolicyLockFixture(t)
	if err := os.RemoveAll(filepath.Join(filepath.Dir(lockPath), "cookbooks")); err != nil {
		t.Fatal(err)
	}

	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"policy", "push", "prod", lockPath, "--config", writeCreateConfig(t, srv.URL)})
	if err := root.Execute(); err != nil {
		t.Fatalf("cinc policy push: %v", err)
	}
	if want := "(0 uploaded, 1 already on the server)"; !strings.Contains(buf.String(), want) {
		t.Errorf("output = %q, want it to contain %q", buf.String(), want)
	}
}

// TestPolicyPushStillFetchesWhatTheServerLacks checks the other side: a
// cookbook the server lacks is still fetched, so a missing source is an error.
func TestPolicyPushStillFetchesWhatTheServerLacks(t *testing.T) {
	var uploads int
	mux := http.NewServeMux()
	mux.HandleFunc("/organizations/acme/cookbook_artifacts", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			uploads++
		}
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	lockPath := writePolicyLockFixture(t)
	if err := os.RemoveAll(filepath.Join(filepath.Dir(lockPath), "cookbooks")); err != nil {
		t.Fatal(err)
	}

	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"policy", "push", "prod", lockPath, "--config", writeCreateConfig(t, srv.URL)})
	if err := root.Execute(); err == nil {
		t.Fatal("expected an error when a cookbook the server lacks can't be fetched")
	}
	if uploads != 0 {
		t.Errorf("made %d write request(s) after a fetch failed; want none", uploads)
	}
}

func TestPolicyPushCommandReportsMissingLock(t *testing.T) {
	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	missing := filepath.Join(t.TempDir(), "Policyfile.lock.json")
	root.SetArgs([]string{"policy", "push", "prod", missing, "--config", writeCreateConfig(t, "http://127.0.0.1:0")})
	if err := root.Execute(); err == nil {
		t.Error("expected an error when the lock file is missing")
	}
}

func TestPolicyExportCommandEndToEnd(t *testing.T) {
	// Export of a path-sourced lock needs no server.
	lockPath := writePolicyLockFixture(t)
	destDir := filepath.Join(t.TempDir(), "bundle")

	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"policy", "export", lockPath, destDir, "--archive", "--config", writeCreateConfig(t, "http://127.0.0.1:0")})

	if err := root.Execute(); err != nil {
		t.Fatalf("cinc policy export: %v", err)
	}
	identifier, _ := cookbookIdentifiers(t, filepath.Join(filepath.Dir(lockPath), "cookbooks", "base"))
	if _, err := os.Stat(filepath.Join(destDir, "cookbook_artifacts", "base-"+identifier, "metadata.rb")); err != nil {
		t.Errorf("exported cookbook missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destDir, "Policyfile.lock.json")); err != nil {
		t.Errorf("exported lock missing: %v", err)
	}
	if _, err := os.Stat(destDir + ".tar.gz"); err != nil {
		t.Errorf("archive missing: %v", err)
	}
	if out := buf.String(); !strings.Contains(out, "Exported policy \"appserver\"") {
		t.Errorf("output = %q", out)
	}
}

// Export needs the server only for chef_server cookbook sources. A lock
// without one exports offline whatever state the config is in; a lock with
// one surfaces the config problem instead of a vague "we don't have a server
// connection" from deep inside the fetch.
func TestPolicyExportResolvesTheServerOnlyWhenTheLockNeedsIt(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(broken, []byte("[default\nnot toml"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("path sources ignore the config", func(t *testing.T) {
		lockPath := writePolicyLockFixture(t)
		root := newRootCmd()
		root.SetOut(io.Discard)
		root.SetArgs([]string{"policy", "export", lockPath, filepath.Join(t.TempDir(), "bundle"), "--config", broken})
		if err := root.Execute(); err != nil {
			t.Fatalf("cinc policy export of a path-sourced lock: %v", err)
		}
	})

	t.Run("chef_server sources report the config error", func(t *testing.T) {
		lockPath := writePolicyLockFixture(t)
		data, err := os.ReadFile(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		var lock map[string]any
		if err := json.Unmarshal(data, &lock); err != nil {
			t.Fatal(err)
		}
		base := lock["cookbook_locks"].(map[string]any)["base"].(map[string]any)
		base["source_options"] = map[string]any{"chef_server": "https://chef.example.test/organizations/acme"}
		base["cache_key"] = "base-1.0.0-chef.example.test"
		if data, err = json.Marshal(lock); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lockPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
		root := newRootCmd()
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		root.SetArgs([]string{"policy", "export", lockPath, filepath.Join(t.TempDir(), "bundle"), "--config", broken})
		err = root.Execute()
		if err == nil {
			t.Fatal("want an error: the lock needs the server and the config is unreadable")
		}
		if strings.Contains(err.Error(), "we don't have a server connection") || !strings.Contains(err.Error(), broken) {
			t.Errorf("error = %q, want the config problem naming %s", err, broken)
		}
	})
}

// TestPolicyExportAcceptsThePolicyfile takes the Policyfile in place of its
// lock, as chef's push and export do: Policyfile.rb means the
// Policyfile.lock.json beside it.
func TestPolicyExportAcceptsThePolicyfile(t *testing.T) {
	lockPath := writePolicyLockFixture(t)
	pf := strings.TrimSuffix(lockPath, ".lock.json") + ".rb"
	destDir := filepath.Join(t.TempDir(), "bundle")

	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"policy", "export", pf, destDir, "--config", writeCreateConfig(t, "http://127.0.0.1:0")})
	if err := root.Execute(); err != nil {
		t.Fatalf("cinc policy export %s: %v", pf, err)
	}
	if _, err := os.Stat(filepath.Join(destDir, "Policyfile.lock.json")); err != nil {
		t.Errorf("exported lock missing: %v", err)
	}
}
