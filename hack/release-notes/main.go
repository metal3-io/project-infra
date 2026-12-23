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
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/blang/semver"
	"github.com/google/go-github/github"
	"github.com/saschagrunert/go-modiff/pkg/modiff"
	"golang.org/x/oauth2"
)

// This tool generates the release notes draft for BMO, CAPM3, IPAM, IRSO and
// ironic-image: the PRs merged since the previous release, sorted by title
// prefix, and the Go dependency changes where the repository has any. Run it
// in a clone of the repository, before the release tag is created.

const (
	features               = ":sparkles: New Features"
	bugs                   = ":bug: Bug Fixes"
	documentation          = ":book: Documentation"
	warning                = ":warning: Breaking Changes"
	other                  = ":seedling: Others"
	unknown                = ":question: Sort these by hand"
	superseded             = ":recycle: Superseded or Reverted"
	repoOwner              = "metal3-io"
	dependencyHeadingLevel = 2
	prFilesPerPage         = 100
	mainBranch             = "main"
	warningTemplate        = ":rotating_light: This is a %s. Use it only for testing purposes.\nIf you find any bugs, file an [issue](https://github.com/" + repoOwner + "/%s/issues/new/).\n\n"
)

var outputOrder = []string{
	warning,
	features,
	bugs,
	documentation,
	other,
	unknown,
	superseded,
}

// repoConfig holds repository specific customization.
type repoConfig struct {
	repoName  string
	imageLine string // %s is the release tag
	// noDependencies leaves out the Go dependency diff, so no dependency PRs
	// are hidden: ironic-image has no Go module, IRSO lists its bumps.
	noDependencies bool
}

var repos = map[string]repoConfig{
	"bmo": {
		repoName:  "baremetal-operator",
		imageLine: "The image for this release is: %s",
	},
	"capm3": {
		repoName:  "cluster-api-provider-metal3",
		imageLine: "The image for this release is: quay.io/metal3-io/cluster-api-provider-metal3:%s@<IMAGE-SHA256-PLACEHOLDER>",
	},
	"ipam": {
		repoName:  "ip-address-manager",
		imageLine: "The container image for this release is: %s",
	},
	"irso": {
		repoName:       "ironic-standalone-operator",
		imageLine:      "The image for this release is: %s",
		noDependencies: true,
	},
	"ironic-image": {
		repoName:       "ironic-image",
		imageLine:      "The image for this release is: %s",
		noDependencies: true,
	},
}

func repoNames() string {
	names := make([]string, 0, len(repos))
	for name := range repos {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func main() {
	repo := flag.String("repo", "", "The repository to generate release notes for: "+repoNames()+".")
	repoPath := flag.String("repoPath", ".", "The local clone of the repository to write the notes in. Defaults to the current directory.")
	releaseTag := flag.String("releaseTag", "", "The tag of the release being prepared, e.g. v1.9.0.")
	output := flag.String("output", "", "File to write the release notes to. Defaults to releasenotes/<releaseTag>.md in the repository, use - for stdout.")
	previousTag := flag.String("previousReleaseTag", "", "The tag to collect changes from. Defaults to the previous release of --releaseTag, set it when releases were skipped.")
	githubToken := flag.String("githubToken", "", "The GitHub token for API access. Should have minimal scopes (e.g., public_repo or contents:read).")
	flag.Parse()

	if err := run(context.Background(), *repo, *repoPath, *releaseTag, *previousTag, *output, *githubToken); err != nil {
		log.Printf("Error: %v", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, repo, repoPath, latestTag, previousTag, output, token string) error {
	cfg, ok := repos[repo]
	if !ok {
		return fmt.Errorf("unknown or missing --repo %q, must be one of: %s", repo, repoNames())
	}
	if latestTag == "" {
		return errors.New("--releaseTag is required")
	}
	repoPath, err := repoRoot(ctx, repoPath)
	if err != nil {
		return err
	}
	lastTag := previousTag
	if lastTag == "" {
		lastTag, err = previousReleaseTag(latestTag)
		if err != nil {
			return fmt.Errorf("getting lastTag: %w", err)
		}
	}
	client, err := newGitHubClient(ctx, token)
	if err != nil {
		return fmt.Errorf("creating GitHub client: %w", err)
	}
	commitHash, err := getCommitHashFromNewTag(ctx, client, cfg, latestTag)
	if err != nil {
		return fmt.Errorf("getting commit hash from latestTag %s: %w", latestTag, err)
	}
	if err := fetchUpstream(ctx, repoPath, cfg.repoName, commitHash, lastTag); err != nil {
		return err
	}
	dependencies := ""
	if !cfg.noDependencies {
		dependencies, err = generateDependencies(ctx, cfg, lastTag, commitHash, modiff.Run)
		if err != nil {
			return fmt.Errorf("generating dependency changes: %w", err)
		}
	}

	// Each commit is "<subject>\x1f<body>\x1e", so neither can be mistaken for the other.
	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "log", "--merges", "--format=%s%x1f%b%x1e", lastTag+".."+commitHash) // #nosec G204:gosec
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("listing merge commits in %s: %w\n%s", repoPath, err, exitErr.Stderr)
		}
		return fmt.Errorf("listing merge commits in %s: %w", repoPath, err)
	}
	commits := parseMergeCommits(string(out))

	merges := map[string][]string{}
	bumps := map[string][]string{}
	for _, c := range commits {
		number, hasPR := parsePRNumber(c.merge)
		if !hasPR && !strings.HasPrefix(c.merge, "Merge") {
			log.Printf("Warning: skipping merge commit with unrecognized subject %q", c.merge)
			continue
		}
		isBump := false
		if hasPR {
			skip, bump, err := skipDependencyPR(ctx, client, cfg, number)
			if err != nil {
				return err
			}
			if skip {
				continue
			}
			isBump = bump
		}

		key, body, skip := classify(c.body)
		if skip || body == "" {
			continue
		}
		line := "- " + body
		if hasPR {
			line = fmt.Sprintf("%s (#%d)", line, number)
		}
		if isBump {
			bumps[key] = append(bumps[key], line)
		} else {
			merges[key] = append(merges[key], line)
		}
	}
	// List the bumps after the other PRs of each section.
	for key, lines := range bumps {
		merges[key] = append(merges[key], lines...)
	}
	// Add empty superseded section, if not alpha/beta/rc, we don't cleanup those notes
	if !isPreRelease(latestTag) {
		merges[superseded] = append(merges[superseded], "- `<insert superseded bumps and reverts here>`")
	}

	var buf bytes.Buffer
	fmt.Fprintln(&buf, "<!-- markdownlint-disable no-inline-html line-length -->")
	fmt.Fprintf(&buf, "# Changes since [%[1]s](https://github.com/%[2]s/%[3]s/tree/%[1]s)\n\n", lastTag, repoOwner, cfg.repoName)

	// print the changes by category
	for _, key := range outputOrder {
		if mergeslice := merges[key]; len(mergeslice) > 0 {
			fmt.Fprintf(&buf, "## %v\n\n", key)
			for _, merge := range mergeslice {
				fmt.Fprintln(&buf, merge)
			}
			fmt.Fprintln(&buf)
		}

		// if we're doing alpha/beta/rc, print breaking changes and hide the rest of the changes
		if key == warning {
			if isAlpha(latestTag) {
				fmt.Fprintf(&buf, warningTemplate, "ALPHA RELEASE", cfg.repoName)
			}
			if isBeta(latestTag) {
				fmt.Fprintf(&buf, warningTemplate, "BETA RELEASE", cfg.repoName)
			}
			if isRC(latestTag) {
				fmt.Fprintf(&buf, warningTemplate, "RELEASE CANDIDATE", cfg.repoName)
			}
			if isPreRelease(latestTag) {
				fmt.Fprintf(&buf, "<details>\n")
				fmt.Fprintf(&buf, "<summary>More details about the release</summary>\n\n")
			}
		}
	}

	if dependencies != "" {
		fmt.Fprintf(&buf, "%s\n", dependencies)
	}

	// then close the details if we had it open
	if isPreRelease(latestTag) {
		fmt.Fprintf(&buf, "</details>\n\n")
	}

	fmt.Fprintf(&buf, cfg.imageLine+"\n", latestTag)
	fmt.Fprintln(&buf, "\n_Thanks to all our contributors!_ 😊")

	if output == "-" {
		_, err = os.Stdout.Write(buf.Bytes())
		return err
	}
	if output == "" {
		output = filepath.Join(repoPath, "releasenotes", latestTag+".md")
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o750); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}
	if err := os.WriteFile(output, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("writing release notes: %w", err)
	}
	log.Printf("Release notes written to %s", output)
	return nil
}

// repoRoot returns the top level of the git repository at path, which must
// have a releasenotes directory.
func repoRoot(ctx context.Context, path string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--show-toplevel").CombinedOutput() // #nosec G204:gosec
	if err != nil {
		return "", fmt.Errorf("%s is not in a git repository, run the tool in the repository to release or set --repoPath: %w\n%s", path, err, out)
	}
	root := strings.TrimSpace(string(out))
	if info, err := os.Stat(filepath.Join(root, "releasenotes")); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s has no releasenotes directory, is it the repository to release?", root)
	}
	return root, nil
}

// fetchUpstream fetches the commit to release up to and the previous release
// tag from upstream into the local repository. Only objects and the tag are
// added; branches, remotes and the working tree are not changed.
func fetchUpstream(ctx context.Context, repoPath, repoName, commitHash, tag string) error {
	url := "https://github.com/" + repoOwner + "/" + repoName + ".git"
	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "fetch", "--quiet", "--no-tags", url, commitHash, "refs/tags/"+tag+":refs/tags/"+tag) // #nosec G204:gosec
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("fetching %s and %s from %s: %w\n%s", commitHash, tag, url, err, out)
	}
	return nil
}

// previousReleaseTag returns the tag to start collecting commits from based on the latestTag.
// For pre-releases and minor releases, it returns the latest minor release tag
// (e.g., for v1.9.0, v1.9.0-beta.0, or v1.9.0-rc.0, it returns v1.8.0).
// For patch releases, it returns the latest patch release tag (e.g., for v1.9.1 it returns v1.9.0).
func previousReleaseTag(latestTag string) (string, error) {
	if isPreRelease(latestTag) || isMinor(latestTag) {
		if index := strings.LastIndex(latestTag, "-"); index != -1 {
			latestTag = latestTag[:index]
		}
		latestTag = strings.TrimPrefix(latestTag, "v")

		semVersion, err := semver.New(latestTag)
		if err != nil {
			return "", fmt.Errorf("parsing semver for %s: %w", latestTag, err)
		}
		switch {
		case semVersion.Minor > 0:
			semVersion.Minor--
		case semVersion.Major > 0:
			semVersion.Major--
		default:
			return "", fmt.Errorf("cannot determine the previous minor release of v%s", latestTag)
		}
		return "v" + semVersion.String(), nil
	}

	latestTag = strings.TrimPrefix(latestTag, "v")

	semVersion, err := semver.New(latestTag)
	if err != nil {
		return "", fmt.Errorf("parsing semver for %s: %w", latestTag, err)
	}
	semVersion.Patch--
	return "v" + semVersion.String(), nil
}

func isAlpha(tag string) bool {
	return strings.Contains(tag, "-alpha.")
}

func isBeta(tag string) bool {
	return strings.Contains(tag, "-beta.")
}

func isRC(tag string) bool {
	return strings.Contains(tag, "-rc.")
}

func isPreRelease(tag string) bool {
	return isAlpha(tag) || isBeta(tag) || isRC(tag)
}

func isMinor(tag string) bool {
	return strings.HasSuffix(tag, ".0")
}

type commit struct {
	merge string // the merge commit subject
	body  string // the PR title: the first non-empty line of the message body
}

// parseMergeCommits parses git log output in the "%s%x1f%b%x1e" format.
func parseMergeCommits(out string) []*commit {
	commits := []*commit{}
	for _, record := range strings.Split(out, "\x1e") {
		subject, body, found := strings.Cut(record, "\x1f")
		if !found {
			continue
		}
		c := &commit{merge: strings.TrimSpace(subject)}
		for _, line := range strings.Split(body, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				c.body = line
				break
			}
		}
		commits = append(commits, c)
	}
	return commits
}

// parsePRNumber returns N from "Merge pull request #N from ...".
func parsePRNumber(merge string) (int, bool) {
	var number int
	if _, err := fmt.Sscanf(merge, "Merge pull request #%d from", &number); err != nil {
		return 0, false
	}
	return number, true
}

// classify returns the section of a PR title and the title without its prefix.
func classify(title string) (key, rest string, skip bool) {
	prefixes := []struct {
		key      string
		prefixes []string
	}{
		{features, []string{":sparkles:", "✨"}},
		{bugs, []string{":bug:", "🐛"}},
		{documentation, []string{":book:", "📖"}},
		{other, []string{":seedling:", "🌱"}},
		{warning, []string{":warning:", "\u26a0\ufe0f", "\u26a0"}}, // with and without the variation selector
	}
	title = strings.TrimSpace(title)
	for _, p := range prefixes {
		for _, prefix := range p.prefixes {
			if strings.HasPrefix(title, prefix) {
				return p.key, strings.TrimSpace(strings.TrimPrefix(title, prefix)), false
			}
		}
	}
	if strings.HasPrefix(title, ":rocket:") || strings.HasPrefix(title, "🚀") {
		return "", "", true
	}
	return unknown, title, false
}

// skipDependencyPR reports whether the PR is already covered by the Dependencies
// section, and whether it is a bump that is kept in the list, after the other PRs.
func skipDependencyPR(ctx context.Context, client *github.Client, cfg repoConfig, number int) (skip, bump bool, err error) {
	pr, resp, err := client.PullRequests.Get(ctx, repoOwner, cfg.repoName, number)
	if err != nil {
		if isNotFound(resp) {
			log.Printf("Warning: PR #%d not found, skipping dependency check: %v", number, err)
			return false, false, nil
		}
		return false, false, fmt.Errorf("getting PR #%d: %w", number, err)
	}
	if !isDependencyPR(pr) {
		return false, false, nil
	}
	if cfg.noDependencies {
		return false, true, nil
	}
	files, err := listPRFiles(ctx, client, cfg.repoName, number)
	if err != nil {
		return false, false, fmt.Errorf("listing files of PR #%d: %w", number, err)
	}
	names := make([]string, 0, len(files))
	goDirective := false
	for _, f := range files {
		names = append(names, f.GetFilename())
		if f.GetFilename() == "go.mod" && changesGoDirective(f.GetPatch()) {
			goDirective = true
		}
	}
	// The Dependencies section lists module versions only, not the Go version.
	if onlyRootGoModuleFiles(names) && !goDirective {
		return true, false, nil
	}
	return false, true, nil
}

func isNotFound(resp *github.Response) bool {
	return resp != nil && resp.StatusCode == http.StatusNotFound
}

// getCommitHashFromNewTag returns the head of main for alpha and beta releases,
// and the head of the release branch (or main, if missing) for the others.
func getCommitHashFromNewTag(ctx context.Context, client *github.Client, cfg repoConfig, newTag string) (string, error) {
	branch := mainBranch
	if !isAlpha(newTag) && !isBeta(newTag) {
		branch = getReleaseBranchFromTag(newTag)
		// Check if branch exist in upstream or not
		_, resp, err := client.Repositories.GetBranch(ctx, repoOwner, cfg.repoName, branch)
		if err != nil {
			if !isNotFound(resp) {
				return "", fmt.Errorf("fetching branch %s: %w", branch, err)
			}
			// If branch does not exist, defaults to main
			branch = mainBranch
		}
	}

	ref, _, err := client.Git.GetRef(ctx, repoOwner, cfg.repoName, "refs/heads/"+branch)
	if err != nil {
		return "", fmt.Errorf("fetching ref for branch %s: %w", branch, err)
	}
	return ref.GetObject().GetSHA(), nil
}

func newGitHubClient(ctx context.Context, token string) (*github.Client, error) {
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	if token == "" {
		return nil, errors.New("GitHub token is required (use --githubToken flag or set GITHUB_TOKEN environment variable)")
	}

	ts := oauth2.StaticTokenSource(
		&oauth2.Token{AccessToken: token},
	)
	tc := oauth2.NewClient(ctx, ts)
	return github.NewClient(tc), nil
}

func isDependencyPR(pr *github.PullRequest) bool {
	if pr.GetUser().GetLogin() == "dependabot[bot]" {
		return true
	}
	for _, label := range pr.Labels {
		switch strings.ToLower(label.GetName()) {
		case "dependencies", "kind/dependencies", "area/dependency":
			return true
		}
	}

	title := strings.TrimSpace(pr.GetTitle())
	if strings.HasPrefix(title, "[release-") {
		if end := strings.Index(title, "]"); end != -1 {
			title = strings.TrimSpace(title[end+1:])
		}
	}
	for _, prefix := range []string{":seedling:", "🌱", ":bug:", "🐛", ":sparkles:", "✨", ":warning:", "\u26a0\ufe0f", "\u26a0"} {
		title = strings.TrimSpace(strings.TrimPrefix(title, prefix))
	}
	title = strings.ToLower(title)
	return strings.HasPrefix(title, "bump ") ||
		strings.HasPrefix(title, "uplift ") ||
		strings.HasPrefix(title, "update dependencies") ||
		strings.HasPrefix(title, "update go dependencies")
}

// listPRFiles returns all files changed by a pull request.
func listPRFiles(ctx context.Context, client *github.Client, repoName string, number int) ([]*github.CommitFile, error) {
	var files []*github.CommitFile
	opts := &github.ListOptions{PerPage: prFilesPerPage}
	for {
		page, resp, err := client.PullRequests.ListFiles(ctx, repoOwner, repoName, number, opts)
		if err != nil {
			return nil, err
		}
		files = append(files, page...)
		if resp.NextPage == 0 {
			return files, nil
		}
		opts.Page = resp.NextPage
	}
}

// changesGoDirective reports whether a go.mod patch changes the go or
// toolchain directive.
func changesGoDirective(patch string) bool {
	for _, line := range strings.Split(patch, "\n") {
		if len(line) == 0 || (line[0] != '+' && line[0] != '-') {
			continue
		}
		if fields := strings.Fields(line[1:]); len(fields) >= 2 && (fields[0] == "go" || fields[0] == "toolchain") {
			return true
		}
	}
	return false
}

// onlyRootGoModuleFiles reports whether every changed file is the root
// module's go.mod or go.sum, i.e. the change is fully described by the
// Dependencies section, which only diffs the root module.
func onlyRootGoModuleFiles(files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		if f != "go.mod" && f != "go.sum" {
			return false
		}
	}
	return true
}

func generateDependencies(ctx context.Context, cfg repoConfig, from, to string, diff func(context.Context, *modiff.Config) (string, error)) (string, error) {
	// Use the same dependency diff engine and heading level as Cluster API.
	config := modiff.NewConfig("github.com/"+repoOwner+"/"+cfg.repoName, from, to, true, dependencyHeadingLevel)
	dependencies, err := diff(ctx, config)
	if err != nil {
		return "", fmt.Errorf("comparing dependencies from %s to %s: %w", from, to, err)
	}
	return strings.NewReplacer(
		"\n### Added\n", "\n### Added\n\n",
		"\n### Changed\n", "\n### Changed\n\n",
		"\n### Removed\n", "\n### Removed\n\n",
	).Replace(dependencies), nil
}

func trimPrereleasePrefix(version string) string {
	if idx := strings.Index(version, "-"); idx != -1 {
		return version[:idx]
	}
	return version
}

func getReleaseBranchFromTag(tag string) string {
	tag = strings.TrimPrefix(tag, "v")
	tag = trimPrereleasePrefix(tag)
	if index := strings.LastIndex(tag, "."); index != -1 {
		tag = tag[:index]
	}
	return "release-" + tag
}
