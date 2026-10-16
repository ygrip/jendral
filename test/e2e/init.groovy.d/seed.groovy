import hudson.model.*
import hudson.security.*
import jenkins.model.Jenkins
import jenkins.security.ApiTokenProperty
import com.cloudbees.hudson.plugins.folder.Folder
import org.jenkinsci.plugins.workflow.job.WorkflowJob
import org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition

Jenkins jenkins = Jenkins.get()
def realm = new HudsonPrivateSecurityRealm(false, false, null)
realm.createAccount("jendral", "jendral-e2e-password")
jenkins.setSecurityRealm(realm)
def auth = new GlobalMatrixAuthorizationStrategy()
auth.add(Jenkins.READ, "jendral")
auth.add(Item.READ, "jendral")
auth.add(Item.BUILD, "jendral")
auth.add(Item.CANCEL, "jendral")
jenkins.setAuthorizationStrategy(auth)
def user = hudson.model.User.getById("jendral", false)
def property = user.getProperty(ApiTokenProperty.class)
def token = property.generateNewToken("jendral-e2e").plainValue
new File(jenkins.rootDir, "jendral-e2e-token").text = token + "\n"
def qa = new Folder(jenkins, "qa")
jenkins.add(qa, "qa")
def regression = new FreeStyleProject(qa, "regression")
qa.add(regression, "regression")
regression.buildersList.add(new hudson.tasks.Shell("echo regression"))
def pipeline = new WorkflowJob(qa, "pipeline")
qa.add(pipeline, "pipeline")
pipeline.setDefinition(new CpsFlowDefinition("node { echo 'pipeline' }", true))
def artifacts = new FreeStyleProject(jenkins, "artifacts")
jenkins.add(artifacts, "artifacts")
artifacts.buildersList.add(new hudson.tasks.Shell("echo hello > out.txt; printf '\\x00\\x01' > bin.dat"))
artifacts.publishersList.add(new hudson.tasks.ArtifactArchiver("*.txt,*.dat"))
def stoppable = new FreeStyleProject(jenkins, "stoppable")
jenkins.add(stoppable, "stoppable")
stoppable.buildersList.add(new hudson.tasks.Shell("sleep 120"))
def organizationScan = new jenkins.branch.OrganizationFolder(jenkins, "org-scan")
organizationScan.onCreatedFromScratch()
organizationScan.getNavigators().add(new org.jenkinsci.plugins.github_branch_source.GitHubSCMNavigator("octocat"))
jenkins.add(organizationScan, "org-scan")
def repositoryScan = new org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject(jenkins, "repository-scan")
repositoryScan.getSourcesList().add(new jenkins.branch.BranchSource(new jenkins.plugins.git.GitSCMSource("https://github.com/octocat/Hello-World.git")))
jenkins.add(repositoryScan, "repository-scan")
jenkins.save()
