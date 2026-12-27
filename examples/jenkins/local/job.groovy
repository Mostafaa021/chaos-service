// Makes the job "chaos" from ../Jenkinsfile. Three things differ from a real pipeline:
// - it runs in this container, not in a pod, so container('chaosctl') changes nothing;
// - the address of the app comes from docker-compose.yml;
// - you choose the experiment when you start a build.
import hudson.model.ParametersDefinitionProperty
import hudson.model.StringParameterDefinition
import jenkins.model.Jenkins
import org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition
import org.jenkinsci.plugins.workflow.job.WorkflowJob

def change = { String text, String from, String to ->
  if (!text.contains(from)) throw new IllegalStateException("job.groovy: the Jenkinsfile has no: ${from}")
  text.replace(from, to)
}

def text = new File('/etc/chaos-jenkins/Jenkinsfile').getText('UTF-8').replace('\r\n', '\n')
def agent = text.substring(text.indexOf('  agent {\n'), text.indexOf('  options {'))
text = change(text, agent, '  agent any\n\n')
text = change(text, "'https://chaos.internal'", "'" + System.getenv('CHAOS_SERVER_URL') + "'")
text = change(text, "'payment-pod-kill'", '"${params.EXPERIMENT}"')
text = 'def container(String name, Closure body) { body() }\n\n' + text

def job = Jenkins.get().getItem('chaos') ?: Jenkins.get().createProject(WorkflowJob, 'chaos')
job.removeProperty(ParametersDefinitionProperty)
job.addProperty(new ParametersDefinitionProperty(
    new StringParameterDefinition('EXPERIMENT', '', 'Name of an experiment that is saved in the app', true)))
job.definition = new CpsFlowDefinition(text, true)   // true: in the sandbox, as in a real Jenkins
job.save()
