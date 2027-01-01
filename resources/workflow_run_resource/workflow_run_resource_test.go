package workflow_run_resource

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/workflow"

	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/page/pages"

	"github.com/goiridium/iridium-laravel/internal/gate"
	"github.com/goiridium/iridium-laravel/internal/resourcetest"
)

// checkout charges an order's card, then waits for its shipment. While broken
// is set the charge fails for good.
type checkout struct {
	Order int    `json:"order"`
	Card  string `json:"card"`
}

var (
	broken   atomic.Bool
	reserved atomic.Int64
)

func shipped(order int) workflow.Token[string] {
	return workflow.Token[string](fmt.Sprintf("orders.%d.shipped", order))
}

func (c checkout) Handle(run *workflow.Run) (string, error) {
	if err := run.Do("reserve stock", func(context.Context) error { reserved.Add(1); return nil }); err != nil {
		return "", err
	}
	if err := run.Do("charge card", func(context.Context) error {
		if broken.Load() {
			return workflow.Fatal(errors.New("the bank declined"))
		}
		return nil
	}); err != nil {
		return "", err
	}
	parcel, err := run.WaitFor(shipped(c.Order))
	return "sent as " + parcel, err
}

// nightly has a name of its own, and nothing to do.
type nightly struct{}

func (*nightly) Handle(*workflow.Run) error { return nil }
func (*nightly) WorkflowName() string       { return "reports.nightly" }

var workflows = []any{checkout{}, &nightly{}}

// meanwhile is what happens to a run between an action's check of it and the
// action, on the bare panel.
var meanwhile func()

func whileChecking(ability auth.Ability[resourcetest.User]) auth.Ability[resourcetest.User] {
	return func(ctx context.Context, u *resourcetest.User) error {
		if meanwhile != nil {
			meanwhile()
		}
		return ability(ctx, u)
	}
}

// serve starts the test app. Its panels hold the runs three ways: /admin
// shows their data to admins, /ops shows it to nobody and has no workflow
// filter, and /bare has the table and the run's page with no check of their
// own, so that only the actions' checks stand.
func serve(t *testing.T) *resourcetest.App {
	t.Helper()
	broken.Store(false)
	reserved.Store(0)
	meanwhile = nil
	return resourcetest.Serve(t, resourcetest.Panels{
		"admin": func() []pages.IPanelItem {
			return []pages.IPanelItem{New(resourcetest.Manage(), Workflows(workflows...), ShowData(resourcetest.Read()))}
		},
		"ops": func() []pages.IPanelItem { return []pages.IPanelItem{New(resourcetest.Manage())} },
		"bare": func() []pages.IPanelItem {
			s := settings{manage: gate.Ability("test", whileChecking(resourcetest.Manage()))}
			view := ViewPage(details(s)).HeaderActions(retryRecord(s), cancelRecord(s))
			return []pages.IPanelItem{Resource("Workflow runs").Pages(ListPage(listTable(s)), view)}
		},
	}, laravel.Options{Workflows: workflows})
}

const (
	list     = "/admin/workflow-runs"
	tableURL = list + "/table/data"
)

// The routes of a run: its page, and its actions on the table and the page.
func view(id workflow.RunID) string { return "/workflow-runs/" + string(id) + "/view" }
func row(id workflow.RunID, action string) string {
	return "/workflow-runs/actions/table/actions/" + string(id) + "/" + action
}
func record(id workflow.RunID, action string) string { return view(id) + "/header-actions/" + action }

// start starts w, and has a worker take it as far as it goes.
func start(t *testing.T, app *resourcetest.App, w any, with ...*workflow.PendingStart) workflow.RunID {
	t.Helper()
	pending := new(workflow.PendingStart)
	if len(with) > 0 {
		pending = with[0]
	}
	id, err := pending.Start(app.Context(), w)
	if err != nil {
		t.Fatal(err)
	}
	app.Work()
	return id
}

// fail starts the checkout of an order whose charge fails.
func fail(t *testing.T, app *resourcetest.App, order int, with ...*workflow.PendingStart) workflow.RunID {
	t.Helper()
	broken.Store(true)
	defer broken.Store(false)
	id := start(t, app, checkout{Order: order, Card: "4242"}, with...)
	assertStatus(t, app, id, workflow.Failed)
	return id
}

func find(t *testing.T, app *resourcetest.App, id workflow.RunID) workflow.RunInfo {
	t.Helper()
	run, found, err := workflow.Find(app.Context(), id)
	if err != nil || !found {
		t.Fatalf("the run %s: %t %v", id, found, err)
	}
	return run
}

func assertStatus(t *testing.T, app *resourcetest.App, id workflow.RunID, want workflow.Status) {
	t.Helper()
	if got := find(t, app, id).Status; got != want {
		t.Errorf("the run is %s, want %s", got, want)
	}
}

func TestTheTableListsTheRuns(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)
	browser.Get(tableURL).AssertOK().AssertSee("No workflow runs found.")

	id := start(t, app, checkout{Order: 7, Card: "4242"}, workflow.Attribute("order", "7").Attribute("customer", "ada").Attribute("iridium.test", "a secret"))
	start(t, app, &nightly{})
	browser.Get("/admin").AssertOK().AssertSee("Workflow runs")
	browser.Get(list).AssertOK().AssertSee(`"pollms":10000`)
	table := browser.Get(tableURL).AssertOK().
		AssertSee("workflow_run_resource.checkout").AssertSee("waiting").AssertSee("customer=ada, order=7").
		AssertSee("reports.nightly").AssertSee("completed").AssertSee("/admin" + view(id)).
		AssertDontSee("4242").AssertDontSee("iridium.test").AssertDontSee("a secret")
	if strings.Index(table.Body, "reports.nightly") > strings.Index(table.Body, "workflow_run_resource.checkout") {
		t.Error("the newest run isn't first")
	}
}

func TestTheFiltersChooseTheRuns(t *testing.T) {
	app := serve(t)
	fail(t, app, 1, workflow.Attribute("run", "declined"))
	start(t, app, checkout{Order: 2}, workflow.Attribute("run", "shipping"))
	start(t, app, &nightly{}, workflow.Attribute("run", "reports"))
	all := []string{"run=declined", "run=shipping", "run=reports"}

	browser := app.As(resourcetest.Operator)
	for query, want := range map[string][]string{
		"":                                 all,
		"filter[Status]=failed":            {"run=declined"},
		"filter[Status]=waiting":           {"run=shipping"},
		"filter[Workflow]=reports.nightly": {"run=reports"},
		"filter[Workflow]=" + registeredName(&checkout{}):                           {"run=declined", "run=shipping"},
		"filter[Workflow]=" + registeredName(checkout{}) + "&filter[Status]=failed": {"run=declined"},
		"filter[Workflow]=reports.nightly&filter[Status]=failed":                    {},
	} {
		table := browser.Get(tableURL + "?" + query).AssertOK()
		for _, run := range all {
			if got := strings.Contains(table.Body, run); got != slices.Contains(want, run) {
				t.Errorf("%q: %s is shown: %t", query, run, got)
			}
		}
	}

	browser.Get(list).AssertOK().AssertSee("Any status").AssertSee("Any workflow")
	browser.Get("/ops/workflow-runs").AssertOK().AssertSee("Any status").AssertDontSee("Any workflow")
}

// save saves the runs numbered from first up to end, such as run-0000, oldest
// first.
func save(t *testing.T, app *resourcetest.App, first, end int) {
	t.Helper()
	ctx := app.Context()
	for i := first; i < end; i++ {
		_, err := workflow.From(ctx).Store().Create(ctx, workflow.NewRun{
			ID: workflow.RunID(fmt.Sprintf("run-%04d", i)), Workflow: "app/workflows.Nightly", Input: "{}", Context: "{}",
			Connection: "database", Queue: "default", CreatedAt: app.Now(), WakeAt: app.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// reaches is the number of runs a page tells the table there are: those up to
// its own last one, and one more when the table can go on.
func reaches(runs int) string { return fmt.Sprintf(`data-total-records="%d"`, runs) }

func TestTheTableLoadsMoreAsItScrolls(t *testing.T) {
	app := serve(t)
	save(t, app, 0, 60)
	browser := app.As(resourcetest.Operator)
	browser.Get(tableURL).AssertOK().AssertSee("run-0059").AssertSee("run-0010").AssertDontSee("run-0009").AssertSeeHTML(reaches(51)).
		AssertSee("workflows.Nightly").AssertDontSee("app/workflows.Nightly")
	browser.Get(tableURL + "?page=2").AssertOK().AssertSee("run-0009").AssertSee("run-0000").AssertDontSee("run-0010").AssertSeeHTML(reaches(60))

	// The browser asks for the rows after the last one it has, and gets none
	// once a new run has moved them: it then loads its rows again.
	const moved = "X-Iridium-Table-Moved"
	next := list + "/table/row?loaded_from_page=2&loaded_through_page=2&row_before=run-0010"
	browser.Get(next).AssertOK().AssertSee("run-0009").AssertSee("run-0000").AssertDontSee("run-0010").AssertHeaderMissing(moved)
	save(t, app, 60, 61)
	browser.Get(next).AssertOK().AssertDontSee("run-0009").AssertHeader(moved, "true")
}

// Reading a page reads the runs above it too, so the table stops at 1,000.
func TestTheTableStopsAtAThousandRuns(t *testing.T) {
	app := serve(t)
	save(t, app, 0, listed+1)
	browser := app.As(resourcetest.Operator)
	browser.Get(tableURL + "?page=19").AssertOK().AssertSee("run-0051").AssertSeeHTML(reaches(951))
	browser.Get(tableURL + "?page=20").AssertOK().AssertSee("run-0050").AssertSee("run-0001").AssertSeeHTML(reaches(listed))
	browser.Get(tableURL + "?page=21").AssertOK().AssertDontSee("run-0000")
}

func TestARunsPageShowsItInFull(t *testing.T) {
	app := serve(t)
	id := fail(t, app, 1, workflow.Attribute("customer", "ada").Attribute("iridium.test", "a secret"))

	shown := app.As(resourcetest.Admin).Get("/admin" + view(id)).AssertOK().
		AssertSee("workflow_run_resource.checkout").AssertSee(string(id)).AssertSee("failed").AssertSee("database:default").
		AssertSee("the bank declined").AssertSee("customer").AssertSee("ada").AssertDontSee("a secret").AssertDontSee("Wakes").
		AssertSee("Input").AssertSee("4242")
	shown.AssertSeeTextInOrder("Steps",
		"reserve stock", "step", "completed", "Tries", "1", "Took", "ms",
		"charge card", "step", "failed", "Tries", "1", "Took", "ms", "Error", "the bank declined")
	shown.AssertDontSeeHTML(`id="Steps_0_Error-label"`) // only the step that failed has an error

	// An operator manages the run without reading its data, and a panel that
	// didn't ask for the data shows it to nobody.
	for role, panel := range map[string]string{resourcetest.Operator: "/admin", resourcetest.Admin: "/ops"} {
		app.As(role).Get(panel + view(id)).AssertOK().AssertSee("charge card").
			AssertDontSee("Input").AssertDontSee("4242")
	}
	app.As(resourcetest.Admin).Get("/admin" + view("nope")).AssertNotFound()
	if _, err := Driver().FindByID(app.Context(), "nope"); !errors.Is(err, driver.ErrNotFound) {
		t.Errorf("a run there isn't: %v", err)
	}
}

func TestAFinishedRunsPageShowsWhatItReturned(t *testing.T) {
	app := serve(t)
	id := start(t, app, checkout{Order: 3, Card: "4242"})
	admin := app.As(resourcetest.Admin)
	admin.Get("/admin" + view(id)).AssertOK().AssertSee("waiting").AssertSee("orders.3.shipped").AssertSee("Not yet")

	if _, err := workflow.Resume(app.Context(), shipped(3), "parcel 9"); err != nil {
		t.Fatal(err)
	}
	app.Work()
	admin.Get("/admin" + view(id)).AssertOK().AssertSee("completed").AssertSee("sent as parcel 9").AssertDontSee("Not yet")
}

// Laravel deletes the data of a run started with PurgeWhenFinished, and can't
// retry it.
func TestAPurgedRunSaysWhyItsDataIsGone(t *testing.T) {
	app := serve(t)
	id := fail(t, app, 1, workflow.PurgeWhenFinished())
	browser := app.As(resourcetest.Admin)
	browser.Get("/admin" + view(id)).AssertOK().AssertSee("Deleted when the run ended").
		AssertDontSee("Input").AssertDontSee("4242").AssertDontSee("the bank declined").
		AssertDontSee(record(id, "retry"))
	browser.Get(tableURL).AssertOK().AssertSee("failed").AssertDontSee(row(id, "retry"))

	for page, action := range map[string]string{list: row(id, "retry"), "/admin" + view(id): record(id, "retry")} {
		res := app.Act(browser, page, "/admin"+action, nil).AssertConflict()
		res.AssertSee("data was deleted")
	}
	assertStatus(t, app, id, workflow.Failed)
}

func TestARetryGoesOnFromTheStepThatFailed(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)
	retry := func(id workflow.RunID, page, action, header, reloads string) {
		t.Helper()
		before := reserved.Load()
		browser.Get(page).AssertOK().AssertSee(action)
		res := app.Act(browser, page, "/admin"+action, nil).AssertOK()
		app.AssertHeader(res, header, reloads)
		app.AssertToast("Run retried")
		assertStatus(t, app, id, workflow.Pending)
		app.Work()
		assertStatus(t, app, id, workflow.Waiting)
		if n := reserved.Load() - before; n != 0 {
			t.Errorf("the retry reserved the stock %d more times", n)
		}
	}
	id := fail(t, app, 1)
	retry(id, tableURL, row(id, "retry"), "HX-Trigger", "refresh-table")
	id = fail(t, app, 2)
	retry(id, "/admin"+view(id), record(id, "retry"), "HX-Location", view(id))
}

func TestOnlyAFailedRunCanBeRetried(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)
	id := start(t, app, &nightly{})
	browser.Get(tableURL).AssertOK().AssertSee("completed").AssertDontSee(row(id, "retry")).AssertDontSee(row(id, "cancel"))
	browser.Get("/admin" + view(id)).AssertOK().AssertDontSee(record(id, "retry")).AssertDontSee(record(id, "cancel"))
	for page, action := range map[string]string{list: row(id, "retry"), "/admin" + view(id): record(id, "retry")} {
		app.Act(browser, page, "/admin"+action, nil).AssertConflict().AssertSee(hasntFailed)
	}
	assertStatus(t, app, id, workflow.Completed)
	app.AssertDatabaseEmpty("jobs")
}

func TestACancelledRunKeepsTheReason(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)

	id := start(t, app, checkout{Order: 1})
	browser.Get(tableURL).AssertOK().AssertSee(row(id, "cancel")).AssertDontSee(row(id, "retry"))
	app.Submit(browser, list, "/admin"+row(id, "cancel")+"/modal/form", url.Values{"Error": {" the customer left "}}).AssertOK()
	app.AssertToast("Run cancelled")
	if run := find(t, app, id); run.Status != workflow.Cancelled || run.Error != "the customer left" {
		t.Errorf("the run is %s, for %q", run.Status, run.Error)
	}
	browser.Get("/admin" + view(id)).AssertOK().AssertSee("Reason").AssertSee("the customer left")

	// From the run's own page, for no reason.
	id = start(t, app, checkout{Order: 2})
	res := app.Submit(browser, "/admin"+view(id), "/admin"+record(id, "cancel")+"/modal/form", url.Values{"Error": {""}}).AssertOK()
	app.AssertHeader(res, "HX-Location", view(id))
	app.AssertToast("Run cancelled")
	if run := find(t, app, id); run.Status != workflow.Cancelled || run.Error != "" {
		t.Errorf("the run is %s, for %q", run.Status, run.Error)
	}
}

func TestAnEndedRunCantBeCancelled(t *testing.T) {
	app := serve(t)
	browser := app.As(resourcetest.Operator)
	id := start(t, app, &nightly{})
	for _, action := range []string{row(id, "cancel"), record(id, "cancel")} {
		browser.WithHeader("HX-Request", "true").Get("/admin" + action + "/modal/form").AssertConflict().AssertSee(hasEnded)
	}
	assertStatus(t, app, id, workflow.Completed)
}

// A worker can change a run between an action's check and the action.
func TestAnActionThatComesTooLateSaysSo(t *testing.T) {
	app := serve(t)
	ctx := app.Context()
	browser := app.As(resourcetest.Operator)

	id := fail(t, app, 1)
	meanwhile = func() {
		if _, err := workflow.Retry(ctx, id); err != nil {
			t.Error(err)
		}
	}
	app.Act(browser, list, "/bare"+row(id, "retry"), nil).AssertOK()
	app.AssertToast("The run wasn't retried", hasntFailed)
	meanwhile = nil
	app.Work()
	assertStatus(t, app, id, workflow.Waiting)

	submits := 0
	meanwhile = func() {
		if submits++; submits < 2 { // the form opens first
			return
		}
		if _, err := workflow.Cancel(ctx, id, "another admin's reason"); err != nil {
			t.Error(err)
		}
	}
	app.Submit(browser, list, "/bare"+row(id, "cancel")+"/modal/form", url.Values{"Error": {"mine"}})
	app.AssertToast(hasEnded)
	if run := find(t, app, id); run.Error != "another admin's reason" {
		t.Errorf("the run was cancelled for %q", run.Error)
	}
}

// Every route refuses a user the ability denies, the actions' on their own
// too: the bare panel's pages let anyone in.
func TestOnlyTheAbilitysUsersGetIn(t *testing.T) {
	app := serve(t)
	failed := fail(t, app, 1)
	waiting := start(t, app, checkout{Order: 2})
	reader := app.As(resourcetest.Reader)

	reader.Get("/admin").AssertOK().AssertDontSee("Workflow runs")
	for _, path := range []string{list, tableURL, "/admin" + view(failed)} {
		reader.Get(path).AssertForbidden().AssertDontSee("checkout")
	}
	if loc := app.NewBrowser().WithoutRedirects().Get(list).Header.Get("Location"); !strings.Contains(loc, "login") {
		t.Errorf("a guest was sent to %q", loc)
	}

	reader.Get("/bare/workflow-runs").AssertOK().AssertSee("checkout").AssertDontSee("/retry").AssertDontSee("/cancel")
	reader.Get("/bare" + view(failed)).AssertOK().AssertSee("charge card").AssertDontSee("header-actions/retry")
	reader.Get("/bare" + view(waiting)).AssertOK().AssertSee("charge card").AssertDontSee("header-actions/cancel")

	for _, panel := range []string{"/admin", "/bare"} {
		for _, action := range []string{row(failed, "retry"), record(failed, "retry")} {
			if res := app.Act(reader, "/bare/workflow-runs", panel+action, nil); res.Status != http.StatusForbidden {
				t.Errorf("%s%s answered %d", panel, action, res.Status)
			}
		}
		for _, action := range []string{row(waiting, "cancel"), record(waiting, "cancel")} {
			if res := reader.WithHeader("HX-Request", "true").Get(panel + action + "/modal/form"); res.Status != http.StatusForbidden {
				t.Errorf("the form of %s%s answered %d", panel, action, res.Status)
			}
			if res := app.Act(reader, "/bare/workflow-runs", panel+action+"/modal/form/action", url.Values{"Error": {"mine"}}); res.Status != http.StatusForbidden {
				t.Errorf("%s%s answered %d", panel, action, res.Status)
			}
		}
	}
	assertStatus(t, app, failed, workflow.Failed)
	assertStatus(t, app, waiting, workflow.Waiting)
}

func TestTookReadsAsLaravelsDoes(t *testing.T) {
	for d, want := range map[time.Duration]string{
		1500 * time.Microsecond:                 "1.5ms",
		1230 * time.Millisecond:                 "1.23s",
		time.Minute:                             "1m",
		61 * time.Second:                        "1m 1s",
		time.Hour + 5*time.Minute + time.Second: "1h 5m",
		24 * time.Hour:                          "1d",
		50*time.Hour + 59*time.Minute:           "2d 2h",
	} {
		if got := took(d); got != want {
			t.Errorf("%s reads as %q, want %q", d, got, want)
		}
	}
}

func TestThePagesNeedAnAbility(t *testing.T) {
	for name, build := range map[string]func(){
		"New":      func() { New(auth.Ability[resourcetest.User](nil)) },
		"ShowData": func() { ShowData(auth.Ability[resourcetest.User](nil)) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if p, _ := recover().(string); !strings.Contains(p, "workflow_run_resource."+name) {
					t.Errorf("panicked with %q", p)
				}
			}()
			build()
		})
	}
}
