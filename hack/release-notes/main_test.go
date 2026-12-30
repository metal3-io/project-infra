/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-github/github"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *github.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := github.NewClient(nil)
	baseURL, err := url.Parse(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	client.BaseURL = baseURL
	return client
}

func TestPreviousReleaseTag(t *testing.T) {
	tests := []struct {
		tag     string
		want    string
		wantErr bool
	}{
		{tag: "v1.9.0", want: "v1.8.0"},
		{tag: "v1.9.0-alpha.0", want: "v1.8.0"},
		{tag: "v1.9.0-beta.1", want: "v1.8.0"},
		{tag: "v1.9.0-rc.0", want: "v1.8.0"},
		{tag: "v1.9.1", want: "v1.9.0"},
		{tag: "v0.15.3", want: "v0.15.2"},
		{tag: "v1.0.0", want: "v0.0.0"},
		{tag: "v34.0.0", want: "v33.0.0"},
		{tag: "v34.0.0-rc.0", want: "v33.0.0"},
		{tag: "v34.1.0", want: "v34.0.0"},
		{tag: "v34.0.1", want: "v34.0.0"},
		{tag: "v0.0.0", wantErr: true},
		{tag: "not-a-tag", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.tag, func(t *testing.T) {
			got, err := previousReleaseTag(tc.tag)
			if (err != nil) != tc.wantErr {
				t.Fatalf("previousReleaseTag(%q) error = %v, wantErr %v", tc.tag, err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("previousReleaseTag(%q) = %q, want %q", tc.tag, got, tc.want)
			}
		})
	}
}

func TestGetReleaseBranchFromTag(t *testing.T) {
	tests := map[string]string{
		"v1.9.1":        "release-1.9",
		"v1.9.0":        "release-1.9",
		"v0.15.0-rc.1":  "release-0.15",
		"v1.9.0-beta.0": "release-1.9",
	}
	for tag, want := range tests {
		if got := getReleaseBranchFromTag(tag); got != want {
			t.Errorf("getReleaseBranchFromTag(%q) = %q, want %q", tag, got, want)
		}
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		title    string
		wantKey  string
		wantRest string
		wantSkip bool
	}{
		{title: ":sparkles: Add thing", wantKey: features, wantRest: "Add thing"},
		{title: "✨ Add thing", wantKey: features, wantRest: "Add thing"},
		{title: ":bug: Fix thing", wantKey: bugs, wantRest: "Fix thing"},
		{title: "🐛 Fix thing", wantKey: bugs, wantRest: "Fix thing"},
		{title: ":book: Docs", wantKey: documentation, wantRest: "Docs"},
		{title: "📖 Docs", wantKey: documentation, wantRest: "Docs"},
		{title: ":seedling: Other", wantKey: other, wantRest: "Other"},
		{title: "🌱 Other", wantKey: other, wantRest: "Other"},
		{title: ":warning: Break", wantKey: warning, wantRest: "Break"},
		{title: "\u26a0\ufe0f Break", wantKey: warning, wantRest: "Break"},
		{title: "\u26a0 Break", wantKey: warning, wantRest: "Break"},
		{title: ":rocket: Release v1.0.0", wantSkip: true},
		{title: "🚀 Release v1.0.0", wantSkip: true},
		{title: "No prefix", wantKey: unknown, wantRest: "No prefix"},
	}
	for _, tc := range tests {
		t.Run(tc.title, func(t *testing.T) {
			key, rest, skip := classify(tc.title)
			if key != tc.wantKey || rest != tc.wantRest || skip != tc.wantSkip {
				t.Errorf("classify(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.title, key, rest, skip, tc.wantKey, tc.wantRest, tc.wantSkip)
			}
		})
	}
}

func TestParsePRNumber(t *testing.T) {
	if n, ok := parsePRNumber("Merge pull request #123 from user/branch"); !ok || n != 123 {
		t.Errorf("got (%d, %v), want (123, true)", n, ok)
	}
	for _, msg := range []string{"Merge commit from fork", "Merge pull request from user/branch", ""} {
		if n, ok := parsePRNumber(msg); ok {
			t.Errorf("parsePRNumber(%q) = (%d, true), want not ok", msg, n)
		}
	}
}

func TestChangesGoDirective(t *testing.T) {
	tests := map[string]bool{
		"@@ -3 +3 @@\n-go 1.25.0\n+go 1.26.0":                                 true,
		"@@ -5 +5 @@\n-toolchain go1.25.1\n+toolchain go1.26.0":               true,
		"@@ -3 +3 @@\n-go 1.25.0 // minimum\n+go 1.26.0 // minimum":           true,
		"@@ -8 +8 @@\n-\tgolang.org/x/net v0.1.0\n+\tgolang.org/x/net v0.2.0": false,
		"@@ -3 +3 @@\n go 1.26.0\n-require foo v1\n+require foo v2":           false,
		"": false,
	}
	for patch, want := range tests {
		if got := changesGoDirective(patch); got != want {
			t.Errorf("changesGoDirective(%q) = %v, want %v", patch, got, want)
		}
	}
}

func TestOnlyRootGoModuleFiles(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  bool
	}{
		{name: "root module bump", files: []string{"go.mod", "go.sum"}, want: true},
		{name: "test module bump", files: []string{"test/go.mod", "test/go.sum"}},
		{name: "hack/tools module bump", files: []string{"hack/tools/go.mod", "hack/tools/go.sum"}},
		{name: "bump across the root and other modules", files: []string{"go.mod", "go.sum", "api/go.mod"}},
		{name: "go version bump also touches the Makefile", files: []string{"Makefile", "go.mod"}},
		{name: "github actions bump", files: []string{".github/workflows/pull-request.yaml"}},
		{name: "base image bump", files: []string{"Dockerfile"}},
		{name: "no files"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := onlyRootGoModuleFiles(tc.files); got != tc.want {
				t.Errorf("onlyRootGoModuleFiles(%v) = %v, want %v", tc.files, got, tc.want)
			}
		})
	}
}

func TestIsDependencyPR(t *testing.T) {
	pr := func(user, title string, labels ...string) *github.PullRequest {
		p := &github.PullRequest{
			Title: github.String(title),
			User:  &github.User{Login: github.String(user)},
		}
		for _, l := range labels {
			p.Labels = append(p.Labels, &github.Label{Name: github.String(l)})
		}
		return p
	}
	tests := []struct {
		name string
		pr   *github.PullRequest
		want bool
	}{
		{name: "dependabot", pr: pr("dependabot[bot]", ":seedling: whatever"), want: true},
		{name: "label", pr: pr("user", "Something", "kind/dependencies"), want: true},
		{name: "bump title", pr: pr("user", ":seedling: Bump foo to v1"), want: true},
		{name: "release branch bump", pr: pr("user", "[release-1.9] 🌱 Bump foo"), want: true},
		{name: "uplift title", pr: pr("user", "Uplift ironic"), want: true},
		{name: "regular PR", pr: pr("user", ":bug: Fix bump handling"), want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDependencyPR(tc.pr); got != tc.want {
				t.Errorf("isDependencyPR() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestListPRFilesFollowsPages(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/"+repoOwner+"/cluster-api-provider-metal3/pulls/42/files" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprint(w, `[{"filename":"Makefile"}]`)
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s?page=2>; rel="next"`, "http://"+r.Host+r.URL.Path))
		fmt.Fprint(w, `[{"filename":"go.mod"},{"filename":"go.sum"}]`)
	})

	files, err := listPRFiles(context.Background(), client, "cluster-api-provider-metal3", 42)
	if err != nil {
		t.Fatalf("listPRFiles() error = %v", err)
	}
	names := []string{}
	for _, f := range files {
		names = append(names, f.GetFilename())
	}
	want := []string{"go.mod", "go.sum", "Makefile"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("listPRFiles() = %v, want %v", names, want)
	}
	if onlyRootGoModuleFiles(names) {
		t.Errorf("a PR that also changes the Makefile must not be treated as a Go module bump")
	}
}

// prServer serves PR 1 as a dependabot PR changing the given files, PR 2 as a
// regular PR, PR 3 as missing and PR 4 as a server error.
func prServer(t *testing.T, files string) *github.Client {
	t.Helper()
	return newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls/1"):
			fmt.Fprint(w, `{"title":"Bump foo","user":{"login":"dependabot[bot]"}}`)
		case strings.HasSuffix(r.URL.Path, "/pulls/1/files"):
			fmt.Fprint(w, files)
		case strings.HasSuffix(r.URL.Path, "/pulls/2"):
			fmt.Fprint(w, `{"title":":bug: Fix","user":{"login":"someone"}}`)
		case strings.HasSuffix(r.URL.Path, "/pulls/3"):
			http.NotFound(w, r)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	})
}

func TestSkipDependencyPR(t *testing.T) {
	const rootOnly = `[{"filename":"go.mod"},{"filename":"go.sum"}]`
	const withActions = `[{"filename":"go.mod"},{"filename":".github/workflows/x.yaml"}]`
	const goBump = `[{"filename":"go.mod","patch":"@@ -3 +3 @@\n-go 1.25.0\n+go 1.26.0"},{"filename":"go.sum"}]`
	tests := []struct {
		name    string
		repo    string
		files   string
		number  int
		want    bool
		bump    bool
		wantErr bool
	}{
		{name: "root-only dependency PR is skipped", repo: "bmo", files: rootOnly, number: 1, want: true},
		{name: "dependency PR touching other files is kept", repo: "capm3", files: withActions, number: 1, bump: true},
		{name: "root-only Go version bump is kept", repo: "capm3", files: goBump, number: 1, bump: true},
		{name: "dependency PR is a bump without a Dependencies section", repo: "irso", files: rootOnly, number: 1, bump: true},
		{name: "regular PR is not a bump without a Dependencies section", repo: "ironic-image", files: rootOnly, number: 2},
		{name: "regular PR is kept", repo: "ipam", files: rootOnly, number: 2, want: false},
		{name: "missing PR is kept", repo: "ipam", files: rootOnly, number: 3, want: false},
		{name: "other API errors abort", repo: "bmo", files: rootOnly, number: 4, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, bump, err := skipDependencyPR(context.Background(), prServer(t, tc.files), repos[tc.repo], tc.number)
			if (err != nil) != tc.wantErr {
				t.Fatalf("skipDependencyPR() error = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("skipDependencyPR() = %v, want %v", got, tc.want)
			}
			if bump != tc.bump {
				t.Errorf("skipDependencyPR() bump = %v, want %v", bump, tc.bump)
			}
		})
	}
}

func TestGetCommitHashFromNewTag(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/branches/release-1.9"):
			fmt.Fprint(w, `{"name":"release-1.9"}`)
		case strings.HasSuffix(r.URL.Path, "/git/refs/heads/release-1.9"):
			fmt.Fprint(w, `{"object":{"sha":"release-sha"}}`)
		case strings.HasSuffix(r.URL.Path, "/git/refs/heads/main"):
			fmt.Fprint(w, `{"object":{"sha":"main-sha"}}`)
		default:
			http.NotFound(w, r)
		}
	})
	tests := map[string]string{
		"v1.9.1":         "release-sha", // patch release uses the release branch
		"v1.9.0-rc.0":    "release-sha", // rc uses the release branch when it exists
		"v1.9.0-beta.0":  "main-sha",
		"v1.9.0-alpha.0": "main-sha",
		"v1.10.0":        "main-sha", // release branch does not exist yet
	}
	for tag, want := range tests {
		got, err := getCommitHashFromNewTag(context.Background(), client, repos["capm3"], tag)
		if err != nil {
			t.Errorf("%s: unexpected error: %v", tag, err)
			continue
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", tag, got, want)
		}
	}
}

func TestImageLine(t *testing.T) {
	tests := map[string]string{
		"bmo":          "The image for this release is: v1.2.3",
		"ipam":         "The container image for this release is: v1.2.3",
		"irso":         "The image for this release is: v1.2.3",
		"ironic-image": "The image for this release is: v1.2.3",
		"capm3":        "The image for this release is: quay.io/metal3-io/cluster-api-provider-metal3:v1.2.3@<IMAGE-SHA256-PLACEHOLDER>",
	}
	for repo, want := range tests {
		if got := fmt.Sprintf(repos[repo].imageLine, "v1.2.3"); got != want {
			t.Errorf("%s: got %q, want %q", repo, got, want)
		}
	}
}

func TestParseMergeCommits(t *testing.T) {
	out := "Merge pull request #1 from a/b\x1f:sparkles: Add X\n\nMerge the old code path\nCo-authored-by: c\n\x1e\n" +
		"Merge pull request #2 from a/c\x1fcommit to the new API\n\x1e\n" +
		"Merge pull request #3 from a/d\x1f\n  Merge requests are now retried\n\x1e\n" +
		"Custom merge\x1f\x1e\n"
	want := []commit{
		{merge: "Merge pull request #1 from a/b", body: ":sparkles: Add X"},
		{merge: "Merge pull request #2 from a/c", body: "commit to the new API"},
		{merge: "Merge pull request #3 from a/d", body: "Merge requests are now retried"},
		{merge: "Custom merge", body: ""},
	}
	got := parseMergeCommits(out)
	if len(got) != len(want) {
		t.Fatalf("got %d commits, want %d", len(got), len(want))
	}
	for i := range want {
		if *got[i] != want[i] {
			t.Errorf("commit %d = %+v, want %+v", i, *got[i], want[i])
		}
	}
}

func TestRepoRoot(t *testing.T) {
	ctx := context.Background()
	notRepo := t.TempDir()
	if _, err := repoRoot(ctx, notRepo); err == nil {
		t.Error("repoRoot() accepted a directory that is not a git repository")
	}

	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if _, err := repoRoot(ctx, repo); err == nil {
		t.Error("repoRoot() accepted a repository without a releasenotes directory")
	}

	sub := filepath.Join(repo, "releasenotes", "sub")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	got, err := repoRoot(ctx, sub)
	if err != nil {
		t.Fatalf("repoRoot() error = %v", err)
	}
	want, _ := filepath.EvalSymlinks(repo)
	if got, _ = filepath.EvalSymlinks(got); got != want {
		t.Errorf("repoRoot() = %q, want %q", got, want)
	}
}
