package failed_job_resource

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/log"
	"go.laravel.com/queue"

	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/page/pages"

	"github.com/goiridium/iridium-laravel/internal/gate"
	"github.com/goiridium/iridium-laravel/internal/resourcetest"
)

// flaky is a job that fails for good while broken is set, with an error of
// two lines.
type flaky struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

var (
	broken atomic.Bool
	ran    atomic.Int64
)

func (j flaky) Handle(context.Context) error {
	if broken.Load() {
		return queue.Fail(errors.New(j.Name + " broke\non the second line"))
	}
	ran.Add(1)
	return nil
}

// only is flaky, one at a time.
type only struct{ flaky }

func (j only) Handle(ctx context.Context) error { return j.flaky.Handle(ctx) }
func (only) JobOptions() queue.Options          { return queue.Options{UniqueFor: time.Hour} }

// serve starts the test app. Its panels hold the failed jobs three ways:
// /admin shows payloads to admins, /ops shows them to nobody, and /bare has
// the table and the record page with no check of their own, so that only the
// actions' checks stand.
func serve(t *testing.T, with ...laraveltest.Option) *resourcetest.App {
	t.Helper()
	return serveWith(t, laravel.Options{}, with...)
}

func serveWith(t *testing.T, options laravel.Options, with ...laraveltest.Option) *resourcetest.App {
	t.Helper()
	options.Jobs = []any{flaky{}, only{}}
	options.Listeners = Live()
	broken.Store(false)
	ran.Store(0)
	return resourcetest.Serve(t, resourcetest.Panels{
		"admin": func() []pages.IPanelItem {
			return []pages.IPanelItem{New(resourcetest.Manage(), ShowPayload(resourcetest.Read()))}
		},
		"ops": func() []pages.IPanelItem { return []pages.IPanelItem{New(resourcetest.Manage())} },
		"bare": func() []pages.IPanelItem {
			s := settings{manage: gate.Ability("test", resourcetest.Manage())}
			list := ListPage(listTable(s))
			view := ViewPage(details(s))
			view.HeaderActions(retryRecord(s, list), deleteRecord(s, list))
			return []pages.IPanelItem{Resource("Failed jobs").Pages(list, view)}
		},
	}, options, with...)
}

const (
	list     = "/admin/failed-jobs"
	tableURL = list + "/table/data"
)

// fail dispatches jobs, and has a worker fail them, in order.
func fail(t *testing.T, app *resourcetest.App, jobs ...any) []string {
	t.Helper()
	broken.Store(true)
	defer broken.Store(false)
	var ids []string
	for _, job := range jobs {
		id, err := queue.Dispatch(app.Context(), job)
		if err != nil {
			t.Fatal(err)
		}
		app.Work()
		ids = append(ids, string(id))
	}
	if got := failed(t, app); len(got) < len(ids) {
		t.Fatalf("%d of %d jobs failed", len(got), len(ids))
	}
	return ids
}

// failed is the IDs of the jobs recorded as failed, the latest first.
func failed(t *testing.T, app *resourcetest.App) []string {
	t.Helper()
	jobs, err := queue.From(app.Context()).Failed().All(app.Context())
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, job := range jobs {
		ids = append(ids, string(job.ID))
	}
	return ids
}

func TestTheTableListsTheFailedJobs(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)
	browser.Get(tableURL).AssertOK().AssertSee("No failed jobs.")

	ids := fail(t, app, flaky{Name: "Digest"}, only{flaky{Name: "Export", Email: "ada@example.com"}})
	browser.Get("/admin").AssertOK().AssertSee("Failed jobs")
	table := browser.Get(tableURL).AssertOK().
		AssertSee("failed_job_resource.flaky").AssertSee("Digest broke").
		AssertSee("failed_job_resource.only").AssertSee("Export broke").
		AssertSee("database:default").AssertSee(list + "/" + ids[0] + "/view").
		AssertDontSee("on the second line").AssertDontSee("ada@example.com")
	if strings.Index(table.Body, "Export broke") > strings.Index(table.Body, "Digest broke") {
		t.Error("the latest failure isn't first")
	}

	browser.Get(tableURL + "?search=digest").AssertOK().AssertSee("Digest broke").AssertDontSee("Export broke")
	browser.Get(tableURL + "?search=second+line").AssertOK().AssertSee("Digest broke").AssertSee("Export broke")
	oldest := browser.Get(tableURL + "?sort[FailedAt]=asc").AssertOK()
	if strings.Index(oldest.Body, "Digest broke") > strings.Index(oldest.Body, "Export broke") {
		t.Error("the table doesn't sort by when a job failed")
	}
}

func TestTheTablePages(t *testing.T) {
	app := serve(t)
	for i := range 30 {
		_, err := db.Table("failed_jobs").InsertGetID(app.Context(), db.Values{
			"job_id": fmt.Sprintf("job-%02d", i), "connection": "database", "queue": "default", "payload": `{"job":"app/jobs.Digest"}`,
			"error": "broke", "failed_at": app.Now().Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	browser := app.As(resourcetest.Operator)
	browser.Get(tableURL).AssertOK().AssertSee("jobs.Digest").AssertDontSee("app/jobs.Digest").
		AssertSee("job-29").AssertSee("job-05").AssertDontSee("job-04")
	browser.Get(tableURL + "?page=2").AssertOK().AssertSee("job-04").AssertSee("job-00").AssertDontSee("job-05")
}

func TestAnAppThatKeepsNoFailedJobsSaysSo(t *testing.T) {
	app := serveWith(t, laravel.Options{Configure: func(cfg *config.Config, _ *config.Env) { cfg.Queue.Failed.Discard = true }})
	browser := app.As(resourcetest.Operator)
	browser.Get(tableURL).AssertOK().AssertSee("doesn&#39;t keep its failed jobs")
	browser.Get(list + "/0190d7a0-0000-7000-8000-000000000000/view").AssertNotFound()
	app.Act(browser, list, list+"/header-actions/table/header-actions/delete-all", nil).AssertOK()
}

func TestAFailedJobsPageShowsItInFull(t *testing.T) {
	app := serve(t)
	broken.Store(true)
	ctx := log.WithHidden(log.With(app.Context(), "tenant", "acme"), "token", "s3cret")
	id, err := queue.Dispatch(ctx, flaky{Name: "Digest", Email: "ada@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	app.Work()

	page := "/failed-jobs/" + string(id) + "/view"
	shown := app.As(resourcetest.Admin).Get("/admin" + page).AssertOK().
		AssertSee("failed_job_resource.flaky").AssertSee("Digest broke\non the second line").
		AssertSee("database:default").AssertSee(string(id)).
		AssertSee("Payload").AssertSee("ada@example.com")
	for _, secret := range []string{"s3cret", "acme"} {
		shown.AssertDontSee(secret)
	}

	// An operator manages the job without reading its payload, and a panel
	// that didn't ask for payloads shows them to nobody.
	for role, path := range map[string]string{resourcetest.Operator: "/admin", resourcetest.Admin: "/ops"} {
		app.As(role).Get(path + page).AssertOK().AssertSee("Digest broke").
			AssertDontSee("Payload").AssertDontSee("ada@example.com").AssertDontSee("s3cret")
	}
	app.As(resourcetest.Admin).Get("/admin/failed-jobs/nope/view").AssertNotFound()
}

func TestARetryRunsTheJobAgain(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)
	ids := fail(t, app, flaky{Name: "Digest"}, flaky{Name: "Export"})

	res := app.Act(browser, list, list+"/actions/table/actions/"+ids[0]+"/retry", nil).AssertOK()
	app.AssertHeader(res, "HX-Trigger", "refresh-table")
	app.AssertToast("Job retried")
	app.AssertRefreshed("failed-jobs")
	if got := failed(t, app); !slices.Equal(got, ids[1:]) {
		t.Errorf("still failed: %q", got)
	}
	app.Work()
	if n := ran.Load(); n != 1 {
		t.Errorf("the retried job ran %d times", n)
	}

	// From the job's own page, which then goes back to the table.
	page := list + "/" + ids[1] + "/view"
	res = app.Act(browser, page, page+"/header-actions/retry", nil).AssertOK()
	app.AssertHeader(res, "HX-Location", `"/admin/failed-jobs"`)
	app.AssertRefreshed("failed-jobs")
	app.Work()
	if n := ran.Load(); n != 2 || len(failed(t, app)) != 0 {
		t.Errorf("%d jobs ran, and %q are still failed", n, failed(t, app))
	}
}

func TestABulkRetryGoesOnPastTheJobsItCant(t *testing.T) {
	app := serve(t)
	ctx := app.Context()
	ids := fail(t, app, flaky{Name: "Digest"}, only{flaky{Name: "Export"}}, flaky{Name: "Elsewhere"}, flaky{Name: "Garbled"}, flaky{Name: "Report"})

	// Another Export holds the unique lock, the third job's connection is
	// gone, and the fourth's payload can't be read.
	if _, err := queue.Dispatch(ctx, only{flaky{Name: "Export"}}); err != nil {
		t.Fatal(err)
	}
	for id, change := range map[string]db.Values{ids[2]: {"connection": "gone"}, ids[3]: {"payload": "{"}} {
		if _, err := db.Table("failed_jobs").WhereEq("job_id", id).Update(ctx, change); err != nil {
			t.Fatal(err)
		}
	}

	browser := app.As(resourcetest.Operator)
	res := app.Act(browser, list, list+"/table/bulk-actions/retry", resourcetest.Selected(ids...)).AssertOK()
	app.AssertHeader(res, "HX-Trigger", "refresh-table")
	app.AssertRefreshed("failed-jobs")
	app.AssertToast("2 of 5 jobs retried", "another one is waiting or running", "its queue connection, gone, isn't configured any more", "which the app's log has")
	if got := failed(t, app); !slices.Equal(got, []string{ids[3], ids[2], ids[1]}) {
		t.Errorf("still failed: %q, of %q", got, ids)
	}
	app.Work()
	if n := ran.Load(); n != 3 { // the two, and the other Export
		t.Errorf("%d jobs ran", n)
	}
	if got := browser.Get(tableURL).AssertOK(); !strings.Contains(got.Body, "Elsewhere broke") {
		t.Error("the refused job left the table")
	}
}

// Two retries of a job at once run it once: the second is refused while the
// first holds the lock, and finds nothing after it.
func TestAJobIsRetriedOnce(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)
	ids := fail(t, app, flaky{Name: "Digest"})
	route := list + "/actions/table/actions/" + ids[0] + "/retry"

	lock := cache.Lock("iridium-laravel:retry-failed-job:"+ids[0], time.Minute)
	if ok, err := lock.Acquire(app.Context()); err != nil || !ok {
		t.Fatalf("the lock: %t %v", ok, err)
	}
	app.Act(browser, list, route, nil).AssertOK()
	app.AssertToast("The job wasn't retried", "it is being retried already")
	if got := failed(t, app); !slices.Equal(got, ids) {
		t.Errorf("still failed: %q", got)
	}
	if _, err := lock.Release(app.Context()); err != nil {
		t.Fatal(err)
	}

	if err := retry(app.Context(), queue.JobID(ids[0])); err != nil {
		t.Fatal(err)
	}
	if err := retry(app.Context(), queue.JobID(ids[0])); !errors.Is(err, isGone) {
		t.Errorf("a second retry: %v", err)
	}
	app.AssertDatabaseCount("jobs", 1)
}

// A worker skips the jobs of a cancelled batch, so Laravel's own retry of one
// loses it. The page refuses instead.
func TestAJobOfACancelledBatchIsKept(t *testing.T) {
	app := serve(t)
	ctx := app.Context()
	browser := app.As(resourcetest.Operator)
	broken.Store(true)
	batch, err := queue.NewBatch(flaky{Name: "Digest"}).Dispatch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	app.Work()
	broken.Store(false)
	ids := failed(t, app)
	if found, ok, err := queue.FindBatch(ctx, batch); err != nil || !ok || !found.Cancelled() || len(ids) != 1 {
		t.Fatalf("the batch isn't cancelled (%v), or its job isn't failed: %q", err, ids)
	}

	app.Act(browser, list, list+"/actions/table/actions/"+ids[0]+"/retry", nil).AssertOK()
	app.AssertToast("The job wasn't retried", "its batch was cancelled")
	if got := failed(t, app); !slices.Equal(got, ids) {
		t.Errorf("still failed: %q", got)
	}

	job, _, err := queue.From(ctx).Failed().Find(ctx, queue.JobID(ids[0]))
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Retry(ctx, job); err != nil {
		t.Fatal(err)
	}
	app.Work()
	if got := failed(t, app); ran.Load() != 0 || len(got) != 0 {
		t.Errorf("Laravel's retry no longer loses the job, so the page needn't refuse it: ran %d, failed %q", ran.Load(), got)
	}
}

func TestTheDriverFindsASelection(t *testing.T) {
	app := serve(t)
	ids := fail(t, app, flaky{Name: "a"}, flaky{Name: "b"}, flaky{Name: "c"})
	many, ok := driver.FindByIDsOf(Driver())
	if !ok {
		t.Fatal("the driver would look each selected job up on its own")
	}
	jobs, err := many.FindByIDs(app.Context(), []string{ids[2], "gone", ids[0], ids[2]})
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, job := range jobs {
		found = append(found, job.ID)
	}
	if want := []string{ids[2], ids[0]}; !slices.Equal(found, want) {
		t.Errorf("found %q, want %q: each once, in the order asked", found, want)
	}
	if _, err := Driver().FindByID(app.Context(), "gone"); !errors.Is(err, driver.ErrNotFound) {
		t.Errorf("a job that is gone: %v", err)
	}
}

func TestEveryDeleteAsksFirst(t *testing.T) {
	app := serve(t)
	ids := fail(t, app, flaky{Name: "a"})
	browser := app.As(resourcetest.Operator)
	const ask = `hx-confirm-title="`
	browser.Get(list).AssertOK().AssertSeeHTML(ask + "Delete this failed job?").
		AssertSeeHTML(ask + "Delete the selected failed jobs?").AssertSeeHTML(ask + "Delete every failed job?")
	browser.Get(list + "/" + ids[0] + "/view").AssertOK().AssertSeeHTML(ask + "Delete this failed job?")
}

func TestDeletedJobsAreGone(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)
	ids := fail(t, app, flaky{Name: "a"}, flaky{Name: "b"}, flaky{Name: "c"}, flaky{Name: "d"}, flaky{Name: "e"}, flaky{Name: "f"})

	res := app.Act(browser, list, list+"/actions/table/actions/"+ids[0]+"/delete", nil).AssertOK()
	app.AssertHeader(res, "HX-Trigger", "refresh-table")
	app.AssertToast("Job deleted")
	app.AssertRefreshed("failed-jobs")
	if got := failed(t, app); len(got) != 5 || slices.Contains(got, ids[0]) {
		t.Errorf("after the row's delete: %q", got)
	}

	page := list + "/" + ids[1] + "/view"
	res = app.Act(browser, page, page+"/header-actions/delete", nil).AssertOK()
	app.AssertHeader(res, "HX-Location", `"/admin/failed-jobs"`)
	app.AssertToast("Job deleted")
	res = app.Act(browser, list, list+"/table/bulk-actions/delete", resourcetest.Selected(ids[2], ids[3])).AssertOK()
	app.AssertHeader(res, "HX-Trigger", "refresh-table")
	app.AssertToast("2 jobs deleted")
	if got := failed(t, app); !slices.Equal(got, []string{ids[5], ids[4]}) {
		t.Errorf("after the page's and the selection's: %q, of %q", got, ids)
	}

	res = app.Act(browser, list, list+"/header-actions/table/header-actions/delete-all", nil).AssertOK()
	app.AssertHeader(res, "HX-Trigger", "refresh-table")
	app.AssertToast("2 jobs deleted")
	app.AssertDatabaseEmpty("failed_jobs").AssertDatabaseEmpty("jobs")
	if ran.Load() != 0 {
		t.Error("a deleted job ran")
	}
}

// Every route refuses a user the ability denies, the actions' on their own
// too: the bare panel's pages let anyone in.
func TestOnlyTheAbilitysUsersGetIn(t *testing.T) {
	app := serve(t)
	ids := fail(t, app, flaky{Name: "Digest"}, flaky{Name: "Export"})
	reader := app.As(resourcetest.Reader)

	reader.Get("/admin").AssertOK().AssertDontSee("Failed jobs")
	view := "/failed-jobs/" + ids[0] + "/view"
	for _, path := range []string{"", "/table/data", "/" + ids[0] + "/view"} {
		reader.Get(list + path).AssertForbidden().AssertDontSee("Digest broke")
	}
	if loc := app.NewBrowser().WithoutRedirects().Get(list).Header.Get("Location"); !strings.Contains(loc, "login") {
		t.Errorf("a guest was sent to %q", loc)
	}

	for _, path := range []string{"/bare/failed-jobs", "/bare" + view} {
		reader.Get(path).AssertOK().AssertSee("Digest broke").
			AssertDontSee(ids[0] + "/retry").AssertDontSee(ids[0] + "/delete").AssertDontSee("delete-all").AssertDontSee("header-actions/retry")
	}
	for _, panel := range []string{"/admin", "/bare"} {
		base := panel + "/failed-jobs"
		for _, action := range []string{
			"/actions/table/actions/" + ids[0] + "/retry",
			"/actions/table/actions/" + ids[0] + "/delete",
			"/table/bulk-actions/retry",
			"/table/bulk-actions/delete",
			"/header-actions/table/header-actions/delete-all",
			strings.TrimPrefix(view, "/failed-jobs") + "/header-actions/retry",
			strings.TrimPrefix(view, "/failed-jobs") + "/header-actions/delete",
		} {
			res := app.Act(reader, "/bare/failed-jobs", base+action, resourcetest.Selected(ids...))
			if res.Status != http.StatusForbidden {
				t.Errorf("%s%s answered %d", base, action, res.Status)
			}
		}
	}
	if got := failed(t, app); len(got) != 2 {
		t.Errorf("a refused user changed the jobs: %q", got)
	}
	app.AssertDatabaseEmpty("jobs")
}

func TestTheAbilityRunsOnceARequest(t *testing.T) {
	app := serve(t)
	fail(t, app, flaky{Name: "a"}, flaky{Name: "b"}, flaky{Name: "c"})
	browser := app.As(resourcetest.Operator)
	resourcetest.Asked()
	browser.Get(tableURL).AssertOK().AssertSee("a broke").AssertSee("c broke")
	if n := resourcetest.Asked(); n != 1 {
		t.Errorf("checked the ability %d times for a table of 3 rows", n)
	}
}

func TestAFailureRefreshesTheTable(t *testing.T) {
	app := serve(t)
	app.As(resourcetest.Operator).Get(list).AssertOK().AssertSee(`"live":true`).AssertSee(`"feid":"failed-jobs"`)
	fail(t, app, flaky{Name: "Digest"})
	app.AssertRefreshed("failed-jobs")
}

func TestThePagesNeedAnAbility(t *testing.T) {
	for name, build := range map[string]func(){
		"New":         func() { New(auth.Ability[resourcetest.User](nil)) },
		"ShowPayload": func() { ShowPayload(auth.Ability[resourcetest.User](nil)) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if p, _ := recover().(string); !strings.Contains(p, "failed_job_resource."+name) {
					t.Errorf("panicked with %q", p)
				}
			}()
			build()
		})
	}
}
