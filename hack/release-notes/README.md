# Release notes tool

Generates the release notes draft for the Metal3 repositories that share the
same release process:

| `--repo` | Repository |
|----------|------------|
| `bmo` | `metal3-io/baremetal-operator` |
| `capm3` | `metal3-io/cluster-api-provider-metal3` |
| `ipam` | `metal3-io/ip-address-manager` |
| `irso` | `metal3-io/ironic-standalone-operator` |
| `ironic-image` | `metal3-io/ironic-image` |

Run it *before* the release tag is created. The output is the base of the
`releasenotes/<tag>.md` file of the release PR; see `docs/releasing.md` in
each repository.

## Usage

Run it in your clone of the repository to release, for example on the
`release-notes-<version>` branch of the release PR. It writes the notes to
`releasenotes/<releaseTag>.md` in that clone. Your branches, remotes and
uncommitted changes are left as they are: the tool only fetches the upstream
commit to release up to and the previous release tag into the clone. For the
Dependencies section, `go-modiff` clones the upstream repository into a
temporary directory, which it removes afterwards.

The tool needs a GitHub token with read-only access, given with
`--githubToken` or in the `GITHUB_TOKEN` environment variable. The examples
below use the environment variable:

```bash
export GITHUB_TOKEN=<token>
```

Either install the tool and run it in the repository:

```bash
go install github.com/metal3-io/project-infra/hack/release-notes@main
cd ~/Code/baremetal-operator
release-notes --repo bmo --releaseTag v0.15.0
```

Or run it from this directory, which also tests local changes to the tool,
and point `--repoPath` at the repository:

```bash
cd hack/release-notes
go run . --repo bmo --releaseTag v0.15.0 --repoPath ~/Code/baremetal-operator
```

The tool fails if the directory is not in a git repository, or the repository
has no `releasenotes` directory.

## Options

| Option | Description |
|--------|-------------|
| `--repo` | Repository to generate the notes for (required) |
| `--releaseTag` | Tag of the release being prepared (required) |
| `--githubToken` | GitHub token, read-only access is enough. Falls back to `GITHUB_TOKEN` |
| `--previousReleaseTag` | Tag to collect changes from. Default: computed from `--releaseTag`, set it when releases were skipped |
| `--repoPath` | Clone of the repository to use. Default: the current directory |
| `--output` | Output file, `-` for stdout. Default: `releasenotes/<tag>.md` in the repository |

## What it does

1. Takes the previous tag: the previous minor release for pre-releases and
   minor releases (`v1.9.0-rc.0` and `v1.9.0` start from `v1.8.0`), the
   previous patch release otherwise (`v1.9.1` starts from `v1.9.0`). The
   first release of a major version starts from `.0` of the previous major
   (`v34.0.0` starts from `v33.0.0`). Use `--previousReleaseTag` if that tag
   does not exist.
1. Lists the PRs merged since then: on `main` for alpha and beta releases, on
   the `release-X.Y` branch (or `main`, if it does not exist yet) otherwise.
1. Sorts them by the title prefix (`:warning:`, `:sparkles:`, `:bug:`,
   `:book:`, `:seedling:`). PRs without a prefix go to "Sort these by hand".
1. Skips dependency PRs that only change the root `go.mod` and `go.sum`.
   These are listed in the Dependencies section, which diffs the root Go
   module. Other dependency PRs, like GitHub Actions or image bumps, and Go
   version bumps, which change the `go` or `toolchain` line of `go.mod`, stay
   in the list, after the other PRs of their section.
   `irso` and `ironic-image` have no Dependencies section and keep all
   dependency PRs in the list, also after the other PRs.
1. Hides everything but the breaking changes in a `<details>` block for
   alpha, beta and rc releases.

## Tests

```bash
go test ./...
```
