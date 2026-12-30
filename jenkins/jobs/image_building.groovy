// NOTE: when this job is triggered as a presubmit test (PR test command), only
// the modifications related to the image building are tested: the "Build disk
// image" stage is the only one that runs the code of the PR. There is no
// presubmit test for modifications done to this pipeline or to the upload,
// promote and verification processes. Those processes require infra
// credentials, so they always run from the main branch and are restricted from
// on demand PR tests.

// Global variables
def ci_git_url, ci_git_branch, ci_git_base, refspec
def CURRENT_END_TIME, GRAFANA_VIEW
def LOG_URL = 'https://log.apps.test.metal3.io/view/?orgId=1&timezone=browser&kiosk'

script {
    ci_git_url   = 'https://github.com/metal3-io/project-infra.git'
    ci_git_branch = (env.PULL_PULL_SHA) ?: 'main'
    ci_git_base = (env.PULL_BASE_REF) ?: 'main'
    refspec = '+refs/heads/' + ci_git_base + ':refs/remotes/origin/' + ci_git_base + ' ' + ci_git_branch
}

// Check out the main branch of the CI repo into the "trusted" directory. Every
// stage after the image build runs its scripts from there, so that the stages
// that bind credentials do not run code from the PR under test.
def checkoutTrusted(String url) {
    dir('trusted') {
        deleteDir()
        checkout([
            $class: 'GitSCM',
            branches: [[name: 'main']],
            doGenerateSubmoduleConfigurations: false,
            userRemoteConfigs: [[url: url, refspec: '+refs/heads/main:refs/remotes/origin/main', credentialsId: 'metal3-clusterctl-github-token']]
        ])
    }
}

def START_TIME = currentBuild.getStartTimeInMillis()
GRAFANA_VIEW = """${LOG_URL}&from=${START_TIME}&to=now&var-pipeline=${env.JOB_NAME}&var-build=${BUILD_NUMBER}"""
currentBuild.description = """<a href='${GRAFANA_VIEW}'>View in log collector</a>"""

pipeline {
    options {
        // We verify the CI images by uploading and testing them as jenkins agents.
        // If multiple jobs would run in parallel, they may overwrite each others image
        // and/or delete them before the test is finished.
        disableConcurrentBuilds()
    }
    agent none
    environment {
        IMAGE_TYPE = "${env.IMAGE_TYPE}"
        METAL3_CI_USER = 'metal3ci'
        KUBERNETES_VERSION = "${env.KUBERNETES_VERSION}"
        CRICTL_VERSION = "${env.CRICTL_VERSION}"
        CRIO_VERSION = "${env.CRIO_VERSION}"
        RT_URL = 'https://artifactory.nordix.org/artifactory'
        CAPM3RELEASEBRANCH = "${env.capm3_release_branch}"
        BMORELEASEBRANCH = "${env.bmo_release_branch}"
        CAPI_VERSION = "${env.CAPI_VERSION}"
        CAPM3_VERSION = "${env.CAPM3_VERSION}"
    }
    stages {
        stage('SCM') {
            matrix {
                agent { label 'metal3ci-8c32gb-ubuntu-oci' }
                options { ansiColor('xterm') }
                axes {
                    axis {
                        name 'IMAGE_OS'
                        values 'ubuntu', 'centos', 'leap'
                    }
                }
                environment {
                    IMAGE_OS = "${IMAGE_OS}"
                }
                stages {
                    stage('Checkout CI Repo') {
                        options {
                            timeout(time: 5, unit: 'MINUTES')
                        }
                        steps {
                            deleteDir()
                            checkout([
                $class: 'GitSCM',
                branches: [[name: ci_git_branch]],
                doGenerateSubmoduleConfigurations: false,
                userRemoteConfigs: [[url: ci_git_url, refspec: refspec, credentialsId: 'metal3-clusterctl-github-token']]
              ])
                        }
                    }
                    stage('Build disk image') {
                        options {
                            timeout(time: 1, unit: 'HOURS')
                        }
                        steps {
                            echo "Building ${IMAGE_OS} ${IMAGE_TYPE} image"
                            script {
                                sh './jenkins/image_building/build-image.sh'
                            }
                        }
                    }
                    stage('Checkout CI Repo main') {
                        options {
                            timeout(time: 5, unit: 'MINUTES')
                        }
                        steps {
                            script {
                                checkoutTrusted(ci_git_url)
                            }
                        }
                    }
                    stage('Upload the new CI Image to OCI candidate') {
                        options {
                            timeout(time: 30, unit: 'MINUTES')
                        }
                        when {
                            expression { env.IMAGE_TYPE == 'ci' }
                        }
                        steps {
                            withCredentials([
                  file(credentialsId: 'metal3-oracle-cloud-api-private-key', variable: 'OCI_KEY_FILE'),
                  file(credentialsId: 'metal3-oracle-paris-env-vars', variable: 'OCI_CLI_ENV_FILE')
                            ]) {
                                script {
                                    sh '''
                                    set -a +x
                                    . "$OCI_CLI_ENV_FILE"
                                    set +a -x
                                    ./trusted/jenkins/image_building/upload-ci-image-oci.sh upload-candidate "$(cat image_name.txt)"
                                    '''
                                }
                            }
                        }
                    }
                    stage('Verify the new node image') {
                        options {
                            timeout(time: 3, unit: 'HOURS')
                        }
                        when {
                            expression { env.IMAGE_TYPE == 'node' }
                        }
                        steps {
                            echo "Testing new ${IMAGE_OS} node image"
                            withCredentials([string(credentialsId: 'metal3-clusterctl-github-token', variable: 'GITHUB_TOKEN')]) {
                                script {
                                    // The image is in the workspace, not next to the trusted scripts
                                    sh '''
                                    echo "Testing $(cat image_name.txt)"
                                    ./trusted/jenkins/image_building/verify-node-image.sh "$(cat image_name.txt)" "$(pwd)"
                                    '''
                                }
                            }
                        }
                        post {
                            always {
                                script {
                                    // Collect the dev-env logs. All matrix cells use the same BUILD_TAG,
                                    // so add IMAGE_OS to the tarball name to keep one archive for each OS.
                                    sh """
                                    ./trusted/jenkins/scripts/dynamic_worker_workflow/fetch_logs.sh || true
                                    mv "logs-${env.BUILD_TAG}.tgz" "logs-${env.BUILD_TAG}-${IMAGE_OS}.tgz" || true
                                    """
                                    archiveArtifacts artifacts: "logs-${env.BUILD_TAG}-${IMAGE_OS}.tgz", allowEmptyArchive: true
                                }
                            }
                        }
                    }
                    stage('Verify the new CI image') {
                        agent { label "metal3ci-${IMAGE_OS}-staging" }
                        options {
                            // This agent only needs the trusted checkout, not the PR code
                            skipDefaultCheckout()
                            timeout(time: 2, unit: 'HOURS')
                        }
                        when {
                            // IMPORTANT: We must evaluate the when block before the agent or we will get stuck
                            // since there is no stagig image available when IMAGE_TYPE is not "ci".
                            beforeAgent true
                            expression { env.IMAGE_TYPE == 'ci' }
                        }
                        steps {
                            echo "Testing new ${IMAGE_OS} CI image"
                            script {
                                checkoutTrusted(ci_git_url)
                            }
                            withCredentials([string(credentialsId: 'metal3-clusterctl-github-token', variable: 'GITHUB_TOKEN')]) {
                                script {
                                    sh './trusted/jenkins/image_building/verify-ci-image.sh'
                                }
                            }
                        }
                        post {
                            always {
                                retire_agent()
                            }
                        }
                    }
                    stage('Upload the new node image') {
                        options {
                            timeout(time: 30, unit: 'MINUTES')
                        }
                        when {
                            // Don't upload from PR tests
                            expression { ci_git_branch == 'main' }
                            expression { env.IMAGE_TYPE == 'node' }
                        }
                        steps {
                            withCredentials([
                              file(credentialsId: 'metal3-oracle-cloud-api-private-key-node-image-uploader', variable: 'OCI_KEY_FILE'),
                              file(credentialsId: 'metal3-oracle-paris-env-vars-node-image-uploader', variable: 'OCI_CLI_ENV_FILE'),
                              ]) {
                                script {
                                    sh '''
                                    set -a +x
                                    . "$OCI_CLI_ENV_FILE"
                                    set +a -x
                                    ./trusted/jenkins/image_building/upload-node-image-oci.sh upload-image "$(cat image_name.txt)"
                                    '''
                                }
                            }
                        }
                    }
                    stage('Generate node image PARs') {
                        options {
                            timeout(time: 30, unit: 'MINUTES')
                        }
                        when {
                            // Don't upload from PR tests
                            expression { ci_git_branch == 'main' }
                            expression { env.IMAGE_TYPE == 'node' }
                        }
                        steps {
                            withCredentials([
                              file(credentialsId: 'metal3-oracle-cloud-api-private-key-node-image-par-generator', variable: 'OCI_KEY_FILE'),
                              file(credentialsId: 'metal3-oracle-paris-env-vars-node-image-par-generator', variable: 'OCI_CLI_ENV_FILE'),
                              ]) {
                                script {
                                    sh '''
                                    set -a +x
                                    . "$OCI_CLI_ENV_FILE"
                                    set +a -x
                                    ./trusted/jenkins/image_building/upload-node-image-oci.sh generate-node-image-pars-if-missing "$(cat image_name.txt)"
                                    '''
                                }
                            }
                        }
                    }
                    stage('Promote OCI candidate to latest') {
                        options {
                            timeout(time: 30, unit: 'MINUTES')
                        }
                        when {
                            // Don't upload from PR tests
                            expression { ci_git_branch == 'main' }
                            beforeAgent true
                            expression { env.IMAGE_TYPE == 'ci' }
                        }
                        steps {
                            withCredentials([
                              file(credentialsId: 'metal3-oracle-cloud-api-private-key', variable: 'OCI_KEY_FILE'),
                              file(credentialsId: 'metal3-oracle-paris-env-vars', variable: 'OCI_CLI_ENV_FILE'),
                              ]) {
                                echo 'Promoting OCI candidate image to latest'
                                script {
                                    sh '''
                                    set -a +x
                                    . "$OCI_CLI_ENV_FILE"
                                    set +a -x
                                    ./trusted/jenkins/image_building/upload-ci-image-oci.sh promote-candidate
                                    '''
                                }
                            }
                        }
                    }
                }
                post {
                    always {
                        retire_agent()
                    }

                }
            }
        }
    }
    post {
        always {
            script {
                CURRENT_END_TIME = System.currentTimeMillis()
                GRAFANA_VIEW = """${LOG_URL}&from=${START_TIME}&to=${CURRENT_END_TIME}&var-pipeline=${env.JOB_NAME}&var-build=${BUILD_NUMBER}"""
                currentBuild.description = """<a href='${GRAFANA_VIEW}'>View in log collector</a>"""
            }
        }
    }
}
