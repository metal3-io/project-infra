# metal3.io Project Infrastructure

We operate a CI Cluster which runs [Prow](prow/README.md) to provide CI and
some GitHub automation.

We also run a [Jenkins](jenkins/README.md) server for some additional CI jobs.

## CI architecture overview

Our CI is split across two systems, each suited to a different kind of job:

- **Prow** coordinates all jobs and directly executes the lightweight ones
  (lint, unit tests, builds, manifest checks) as pods inside its own
  Kubernetes cluster.
- **Jenkins** ([jenkins.nordix.org](https://jenkins.nordix.org)) executes the
  heavier jobs that Prow triggers but doesn't run itself — e2e, integration,
  conformance, and upgrade test suites. Jenkins provisions either a cloud VM
  or, for bare-metal-lab jobs, dispatches to persistent physical hardware.

Prow also runs **Tide**, which automatically merges PRs once they pass
required checks and carry the necessary labels (`lgtm`, `approved`).

Job definitions for the Jenkins side live in this repo's
[`jenkins/jobs/jjb/`](jenkins/jobs/jjb/) directory (JJB YAML format) and
reference pipeline scripts in the [`jenkins/jobs/`](jenkins/jobs/) directory.
See [`jenkins/jobs/jjb/defaults.yml`](jenkins/jobs/jjb/defaults.yml) for the
exact pipeline-to-script mapping.

## Review and testing in project-infra

The jobs of this repository use infra credentials, so triggering tests here is
more restricted than in the other Metal3 repositories. The rules are set by
the `metal3-io/project-infra` entry under `triggers` in
[`prow/config/plugins.yaml`](prow/config/plugins.yaml).

- Only members of the `metal3-io` GitHub organization can trigger tests.
  Repository collaborators who are not organization members cannot.
- `/ok-to-test` is ignored. A PR from someone outside the organization is never
  marked as trusted, and its author cannot trigger tests.
- To test such a PR, an organization member reviews the changes and comments
  `/test all` or `/test <job>`. This has to be repeated after every push.
- The same applies to PRs opened by bots, such as Renovate and Dependabot.
- Review is not affected: `/lgtm` and `/approve` still follow the `OWNERS`
  file.

The image building jobs (`metal3-ci-image-building` and
`metal3-node-image-building`) have one more limit. On a PR they only test
changes to the image build itself. The pipeline script and the upload, promote
and verification steps always run from `main`, because they use infra
credentials.
