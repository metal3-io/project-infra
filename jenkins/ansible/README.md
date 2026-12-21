# Metal³ CI infrastructure-as-code: Ansible

## Prerequisites (external to this repository)

- the 1password CLI ("op") as well as an appropriate service
  account token
- OpenTofu
- cloud credentials and client configuration
- object store bucket ("tofu")
- object store credentials
- a Netlify API token
- SSH client configuration
   - access to the CI jumphost
   - private half of the configured key pair
    ("metal3ci-keypair") used for the network address range
    ("metal3-ci-net")
- GitHub [application](https://plugins.jenkins.io/github-oauth/#plugin-content-setup)
   - authz callback URL domain must match config.traefik.host\_fqdn

## Credentials (see vault)

- Cloud
- _Netlify_ (_exception_!)
- GPG

## Usage

- export environment variables
   - OP\_SERVICE\_ACCOUNT\_TOKEN (see vault)
   - NETLIFY\_API\_TOKEN (at present the service account - or
    vault - has _no_ token, you **need** your own!)
- `ansible-playbook site.yaml`

### Variables of note

(and their _defaults_; refer to [configuration](./vars/test.yaml) and role
defaults [[host](./roles/host/defaults/main.yaml),
[application](./roles/application/defaults/main.yaml)] for the complete list)

- config.onepassword.vault (_Jenkins-OCI_)
- config.cloud.type (_unset_)
- config.cloud.workspace (_unset_)
- config.cloud.instance\_name (_unset_)
- config.cloud.jumphost\_name (_unset_)
- config.cloud.access\_networks (_unset_)
- config.cloud.ensure\_access\(_false_)
- config.os.update (_yes_)
- config.gpg.cache\_ttl\_seconds (_600_)
- config.images.\* (_component image digests_)
- config.grafana.protect (_no_)
- config.traefik.host\_fqdn (_jenkins.apps.test.metal3.io_)
- config.jenkins.restart\_allowed (_no_; _yes_ for staging)
- config.jenkins.force\_jobs (_no_)
- config.jenkins.jobs.repo (`https://github.com/metal3-io/project-infra.git`)
- config.jenkins.jobs.branch (_main_)

#### config.jenkins.restart\_allowed

Whether the playbook may restart the Jenkins service when a task changes
something that requires it (plugins, secrets, container definition). When
`no`, the changes are still applied but Jenkins keeps running the old state
until it is restarted manually (`systemctl restart jenkins` on the host).
The restart is not graceful: running builds are cut off, so put Jenkins into
"Prepare for Shutdown" and wait for the builds to finish first.

```shell
# apply a Jenkins update without restarting
ansible-playbook site.yaml -e env=test --tags jenkins \
  -e '{"config":{"jenkins":{"restart_allowed":false}}}'

# allow the restart, e.g. when updating plugins on an idle instance
ansible-playbook site.yaml -e env=test --tags jenkins \
  -e '{"config":{"jenkins":{"restart_allowed":true}}}'
```

#### config.jenkins.force\_jobs

The job definitions are updated (`jenkins-jobs test` and `update`) only when
the checkout of the job definitions changed since the previous run. Set this
to `yes` to run both regardless, e.g. after a run with `--skip-tags jobs`
already pulled new commits, or to re-apply the definitions after jobs were
changed by hand in Jenkins.

```shell
ansible-playbook site.yaml -e env=test --tags jenkins \
  -e '{"config":{"jenkins":{"force_jobs":true}}}'
```

#### config.jenkins.jobs.repo and config.jenkins.jobs.branch

The Git repository and branch the job definitions are taken from. Override
them to try out job definitions from a fork or a branch before they are merged:

```shell
ansible-playbook site.yaml -e env=test --tags jenkins \
  -e '{"config":{"jenkins":{"jobs":{"repo":"https://github.com/<org or user>/project-infra.git","branch":"<branch>"}}}}'
```

Jobs that are missing from that branch are deleted from Jenkins, so keep the
branch up to date with `main`. Only the job definitions come from there: the
jobs still load their pipeline scripts from the repository and branch set in
the job definitions. The next run without the override applies `main` again.

### Tags

- "_tf_" or "_cloud_" wraps OpenTofu to provision cloud
  infrastructure (can be run separately as well as omitted)
- per-service tags i.e. "_socket-proxy_", "_traefik_" and "_jenkins_"
   - the "jenkins" task also recognizes "_plugins_" and "_jobs_"
