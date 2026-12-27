# A real Jenkins with the plugins that the Jenkinsfile needs, and chaosctl.
# The build context is examples/jenkins.
FROM chaos-service/chaosctl:latest AS chaosctl

# 2.580.3-lts
FROM jenkins/jenkins:lts-alpine@sha256:0b1ae98a2220d9095f623658682dc8459a68d39c293d69425697873d1317bd0d
COPY local/plugins.txt /usr/share/jenkins/ref/plugins.txt
RUN jenkins-plugin-cli --plugin-file /usr/share/jenkins/ref/plugins.txt
COPY --from=chaosctl /usr/local/bin/chaosctl /usr/local/bin/chaosctl
COPY Jenkinsfile local/jenkins.yaml /etc/chaos-jenkins/
# Jenkins runs the scripts of this folder at every start. ".override": also replace
# the copy in an existing volume, so that an update changes the job.
COPY local/job.groovy /usr/share/jenkins/ref/init.groovy.d/job.groovy.override
