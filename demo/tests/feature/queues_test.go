package feature_test

import (
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/workflow"

	"app/models"
)

// The admin panel's Failed jobs and Workflow runs pages are
// iridium-laravel's, here with the demo's jobs and workflows.
const (
	failedJobs   = "/admin/failed-jobs"
	workflowRuns = "/admin/workflow-runs"
)

// busyNewsroom is a newsroom whose drafts have each failed a job and a run.
func busyNewsroom(t *testing.T) *newsroom {
	t.Helper()
	n := newNewsroom(t, laraveltest.Queue("database"))
	n.client.Seed("queues")
	n.work(t)
	return n
}

func (n *newsroom) work(t *testing.T) {
	t.Helper()
	if res := n.client.Command("queue:work --stop-when-empty"); res.Err != nil {
		t.Fatalf("queue:work: %v\n%s", res.Err, res.Stderr)
	}
}

func (n *newsroom) failedJobs(t *testing.T) []queue.FailedJob {
	t.Helper()
	failed, err := queue.From(n.client.Context()).Failed().All(n.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	return failed
}

func (n *newsroom) runs(t *testing.T, filter workflow.Filter) []workflow.RunSummary {
	t.Helper()
	runs, err := workflow.Runs(n.client.Context(), filter)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestAnAdminRetriesWhatADraftFailed(t *testing.T) {
	n := busyNewsroom(t)
	admin := n.as(&n.admin)
	const draft = "Ada&#39;s draft"
	admin.Get("/admin").AssertOK().AssertSee("Failed jobs").AssertSee("Workflow runs")
	admin.Get(failedJobs + "/table/data").AssertOK().AssertSee("jobs.SharePost").AssertSee(draft).AssertDontSee("Ada&#39;s post")
	jobs, runs := n.failedJobs(t), n.runs(t, workflow.Filter{Status: workflow.Failed})
	if len(jobs) != 2 || len(runs) != 2 {
		t.Fatalf("%d jobs and %d runs failed, want one of each for both drafts", len(jobs), len(runs))
	}
	admin.Get(workflowRuns + "/table/data?filter[Status]=failed").AssertOK().AssertSee("workflows.PromotePost").AssertDontSee("workflows.ReviewPost")
	admin.Get(workflowRuns + "/" + string(runs[0].ID) + "/view").AssertOK().AssertSee("check the post").AssertSee("post_id")

	if _, err := model.Query[models.Post]().WhereEq("published", false).Update(n.client.Context(), map[string]any{"published": true}); err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		act(t, admin, failedJobs, failedJobs+"/actions/table/actions/"+string(job.ID)+"/retry", nil).AssertOK()
	}
	for _, run := range runs {
		act(t, admin, workflowRuns, workflowRuns+"/actions/table/actions/"+string(run.ID)+"/retry", nil).AssertOK()
	}
	n.work(t)
	if jobs := n.failedJobs(t); len(jobs) != 0 {
		t.Errorf("%d jobs are still failed", len(jobs))
	}
	if waiting := n.runs(t, workflow.Filter{Status: workflow.Waiting}); len(waiting) != 4 {
		t.Errorf("%d promotions give their readers a day, want every post's", len(waiting))
	}
}

func TestOnlyAdminsManageTheQueues(t *testing.T) {
	n := busyNewsroom(t)
	ada := n.as(&n.ada)
	ada.Get("/admin").AssertOK().AssertDontSee("Failed jobs").AssertDontSee("Workflow runs")
	job, run := n.failedJobs(t)[0], n.runs(t, workflow.Filter{Status: workflow.Failed})[0]
	for _, page := range []string{
		failedJobs, failedJobs + "/table/data", failedJobs + "/" + string(job.ID) + "/view",
		workflowRuns, workflowRuns + "/table/data", workflowRuns + "/" + string(run.ID) + "/view",
	} {
		ada.Get(page).AssertForbidden()
	}
	for _, action := range []string{
		failedJobs + "/actions/table/actions/" + string(job.ID) + "/retry",
		workflowRuns + "/actions/table/actions/" + string(run.ID) + "/retry",
	} {
		act(t, ada, "/admin", action, nil).AssertForbidden()
	}
}
