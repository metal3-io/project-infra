# Baremetal Lab Setup

**Note:** The Ansible playbooks and scripts in this directory are kept so that
stakeholders can use them to deploy Metal3 in their own baremetal labs. The
upstream Metal3 CI does not use them: there is no Prow trigger or Jenkins job
for the baremetal lab.

The Bare Metal Lab needs some special treatment compared to other pipelines
since it does not use VMs for the target cluster. This is taken care of in the
`deploy-lab.yaml` playbook.

## Ansible installation

`sudo pip3 install ansible`

## Running the playbook

* Comment/uncomment the hosts you want to use in the `vars` section of
  `deploy-lab.yaml`
* Set environment variables `BML_ILO_USERNAME` and `BML_ILO_PASSWORD` for the
  login to the bare metal hosts

Then:

`ansible-playbook ./deploy-lab.yaml -u <user> --ask-become-pass`
