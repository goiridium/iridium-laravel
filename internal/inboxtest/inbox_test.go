// Package inboxtest tests Plugin.Notifications, the queue helpers that tell
// users how their work ended, and the flag and cache helpers. A process
// serves one Iridium app, built by the first application's plugin, so these
// tests have a package of their own, whose app has the inbox.
package inboxtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/feature"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	lnotification "go.laravel.com/notification"
	"go.laravel.com/queue"
	"go.laravel.com/schema"
	"go.laravel.com/webtest"
	"go.laravel.com/workflow"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/iridium"
	inotification "github.com/goiridium/iridium/core/notification"
	"github.com/goiridium/iridium/core/page/example"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/network/middleware"
	"github.com/goiridium/iridium/network/sse"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/iridiumtest"
)

// User is the test app's user.
type User struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	Email         string    `json:"email"`
	Password      string    `json:"-"`
	RememberToken *string   `json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (u User) AuthIdentifier() string { return strconv.FormatInt(u.ID, 10) }
func (u User) AuthPassword() string   { return u.Password }
func (u User) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}
	return *u.RememberToken
}

var migrations = []db.Migration{
	{Name: "0001_create_users_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "users", func(table *schema.Blueprint) {
			table.ID()
			table.String("name")
			table.String("email").Unique()
			table.String("password")
			table.RememberToken()
			table.Timestamps()
		})
	}},
	{Name: "0002_create_queue_tables", Run: queue.CreateTables},
	{Name: "0003_create_workflow_tables", Run: workflow.CreateTables},
	{Name: "0004_create_stamps_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "stamps", func(table *schema.Blueprint) {
			table.ID()
			table.String("name")
		})
	}},
}

// stamp is a job that writes a row to stamps, or fails for good when Fail
// is set. Each run refreshes "stamps".
type stamp struct {
	Name string `json:"name"`
	Fail bool   `json:"fail"`
}

func (j stamp) Handle(ctx context.Context) error {
	if j.Fail {
		return queue.Fail(errors.New("stamp: told to fail"))
	}
	return db.Table("stamps").Insert(ctx, db.Values{"name": j.Name})
}

func (stamp) Middleware() []queue.Middleware {
	return []queue.Middleware{iridiumlaravel.Progress("stamps")}
}

// flow is a workflow that ends at once, fails when Fail is set, or sleeps
// for an hour when Sleep is.
type flow struct {
	Fail  bool `json:"fail"`
	Sleep bool `json:"sleep"`
}

func (f flow) Handle(run *workflow.Run) error {
	if f.Fail {
		return workflow.Fatal(errors.New("flow: told to fail"))
	}
	if f.Sleep {
		return run.Sleep(time.Hour)
	}
	return nil
}

// parent is a workflow whose step starts a flow.
type parent struct{}

func (parent) Handle(run *workflow.Run) error {
	return run.Do("start a flow", func(ctx context.Context) error {
		_, err := workflow.Start(ctx, flow{})
		return err
	})
}

// exports is a flag that is on while exportsOn is.
var (
	exportsOn atomicBool
	exports   = feature.Define("exports", func(context.Context, feature.Global) (bool, error) { return exportsOn.get(), nil })
	// unknown is a flag the app doesn't register.
	unknown = feature.Define("unknown", func(context.Context, feature.Global) (bool, error) { return true, nil })
)

type atomicBool struct {
	mu sync.Mutex
	on bool
}

func (b *atomicBool) set(on bool) { b.mu.Lock(); b.on = on; b.mu.Unlock() }
func (b *atomicBool) get() bool   { b.mu.Lock(); defer b.mu.Unlock(); return b.on }

var errAnswer = errors.New("the answer isn't ready")

// adminApp is a panel at /admin that requires sign-in, with test routes:
// /admin/_test/flag tells whether exports (and unknown) are on, and
// /admin/_test/cached tells what Cached gives, computing it once a minute.
func adminApp(mux *http.ServeMux, cfg *iconfig.IridiumConfig) (*iridium.IridiumApp, error) {
	mux.HandleFunc("GET /admin/_test/flag", func(w http.ResponseWriter, r *http.Request) {
		ctx := ctxbase.NewContext(r, w)
		on, err := iridiumlaravel.Active(&ctx, exports)
		_, unknownErr := iridiumlaravel.Active(&ctx, unknown)
		gate, gateErr := iridiumlaravel.Feature[*ctxbase.Context](exports)(&ctx)
		_, unknownGateErr := iridiumlaravel.Feature[*ctxbase.Context](unknown)(&ctx)
		fmt.Fprintf(w, "exports %t (fails %t), gate %t %d (fails %t), unknown fails %t %t", on, err != nil, gate.Allowed, gate.Status, gateErr != nil, unknownErr != nil, unknownGateErr != nil)
	})
	computed := 0
	mux.HandleFunc("GET /admin/_test/cached", func(w http.ResponseWriter, r *http.Request) {
		ctx := ctxbase.NewContext(r, w)
		answer, err := iridiumlaravel.Cached(&ctx, "answer", time.Minute, func(context.Context) (int, error) {
			computed++
			if r.URL.Query().Has("fail") {
				return 0, errAnswer
			}
			return 40 + computed, nil
		})
		fmt.Fprintf(w, "answer %d (fails %t)", answer, errors.Is(err, errAnswer))
	})
	p := panel.New(mux).
		ID("admin").
		Path("admin").
		PanelItems(example.GetDefaultDashboard()).
		Middleware(middleware.Recovery, middleware.SecurityHeaders, middleware.CSRF).
		PanelMiddleware(middleware.Compression, middleware.Spa, middleware.ErrorPages)
	p.AuthMiddleware(middleware.RequireUserAccount)
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(p), nil
}

// served is the plugin of the latest serve, whose App is the process's.
var served *iridiumlaravel.Plugin

func serve(t *testing.T, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	plugin := iridiumlaravel.New(adminApp).SignInWithLaravel[User]().Notifications()
	served = plugin
	options := laravel.Options{
		Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[User]{}) },
		Migrations: migrations,
		Packages:   []laravel.Package{plugin},
		Jobs:       []any{stamp{}},
		Workflows:  []any{flow{}, parent{}},
		Features:   []feature.Definition{exports},
		Drivers:    []db.Driver{postgres.Driver},
	}
	env := laraveltest.Env(map[string]string{
		"DATABASE_URL":   "sqlite:storage/test.sqlite",
		"SESSION_DRIVER": "memory",
		"CACHE_STORE":    "memory",
		"FEATURE_STORE":  "memory",
	})
	return iridiumtest.New(t, options, append([]laraveltest.Option{env}, with...)...)
}

func createUser(t *testing.T, client *laraveltest.Client, name string) User {
	t.Helper()
	u := User{Name: name, Email: strings.ToLower(name) + "@example.com", Password: "x"}
	if err := model.Create(client.Context(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

// note is a Laravel notification carrying an Iridium Message.
type note struct {
	Message iridiumlaravel.Message
}

func (n note) Messages(context.Context, *User) (lnotification.Messages, error) {
	return lnotification.Messages{Channels: []any{n.Message}}, nil
}

// inboxEntry is a notification in a user's inbox, as "type: title".
func inbox(t *testing.T, client *laraveltest.Client, u User) []string {
	t.Helper()
	type row struct {
		Title string `json:"title"`
		Type  string `json:"type"`
	}
	rows, err := db.Table(iridiumlaravel.NotificationsTable).WhereEq("user_id", strconv.FormatInt(u.ID, 10)).OrderBy("created_at").Get[row](client.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Type+": "+r.Title)
	}
	return out
}

// broadcasts collects what Iridium's broker sends.
type broadcasts struct {
	mu  sync.Mutex
	got []sse.Envelope
}

func capture(t *testing.T) *broadcasts {
	t.Helper()
	got := &broadcasts{}
	broker := served.App().Broker()
	broker.Relay(func(e sse.Envelope) {
		got.mu.Lock()
		got.got = append(got.got, e)
		got.mu.Unlock()
	})
	t.Cleanup(func() { broker.Relay(nil) })
	return got
}

// take returns what was sent since the last take, each as "user N: event"
// for a user's message and "refresh FEID" for a refresh.
func (b *broadcasts) take() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []string{}
	for _, e := range b.got {
		var m struct {
			Type    string          `json:"type"`
			Event   string          `json:"event"`
			Payload json.RawMessage `json:"payload"`
		}
		_ = json.Unmarshal([]byte(e.Content), &m)
		switch {
		case e.UserID != "":
			out = append(out, fmt.Sprintf("user %s: %s", e.UserID, cmpOr(m.Event, m.Type, e.Key)))
		default:
			out = append(out, "refresh "+strings.TrimPrefix(e.Key, "sync-"))
		}
	}
	b.got = nil
	return out
}

func cmpOr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func TestALaravelNotificationReachesTheInbox(t *testing.T) {
	client := serve(t)
	ada, bob := createUser(t, client, "Ada"), createUser(t, client, "Bob")
	ctx := client.Context()
	if err := lnotification.Send(ctx, note{iridiumlaravel.Message{Title: "Your export is ready", Type: "success", Inbox: true}}, &ada); err != nil {
		t.Fatal(err)
	}
	if got := inbox(t, client, ada); !slices.Equal(got, []string{"success: Your export is ready"}) {
		t.Fatalf("Ada's inbox: %q", got)
	}

	browser := client.NewBrowser().ActingAs(&ada)
	home := browser.Get("/admin").AssertOK()
	if !regexp.MustCompile(`ir-persisted-notifications-badge[^>]*>\s*1\s*<`).MatchString(home.Body) {
		t.Errorf("the panel's bell doesn't count 1 unread:\n%s", home.Body)
	}
	browser.Get("/admin/ir/notifications").AssertOK().AssertSee("Your export is ready")
	client.NewBrowser().ActingAs(&bob).Get("/admin/ir/notifications").AssertOK().AssertDontSee("Your export is ready")

	id, err := db.Table(iridiumlaravel.NotificationsTable).WhereEq("user_id", ada.ID).Value[string](ctx, "id")
	if err != nil {
		t.Fatal(err)
	}
	post(t, browser, home, "/admin/ir/notifications/"+id+"/read").AssertStatus(http.StatusNoContent)
	if unread, _ := db.Table(iridiumlaravel.NotificationsTable).WhereNull("read_at").Count(ctx); unread != 0 {
		t.Errorf("%d unread after Ada read it", unread)
	}
	if count := browser.Get("/admin/ir/notifications/count").AssertOK(); strings.Contains(count.Body, "badge") {
		t.Errorf("the count still shows a badge: %s", count.Body)
	}
	bobs := client.NewBrowser().ActingAs(&bob)
	post(t, bobs, bobs.Get("/admin").AssertOK(), "/admin/ir/notifications/"+id+"/delete").AssertStatus(http.StatusNotFound)
	post(t, browser, home, "/admin/ir/notifications/"+id+"/delete").AssertStatus(http.StatusNoContent)
	if got := inbox(t, client, ada); len(got) != 0 {
		t.Errorf("Ada's inbox after she deleted it: %q", got)
	}
}

// post posts to an inbox route as htmx does, with the CSRF token of a page
// loaded before.
func post(t *testing.T, browser *laraveltest.Client, loaded *webtest.Response, path string) *webtest.Response {
	t.Helper()
	return browser.WithHeader("HX-Request", "true").WithHeader("X-CSRF-Token", loaded.Header.Get("X-CSRF-Token")).Post(path, nil)
}

func TestAToastGoesToTheUsersPagesOnly(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "Ada")
	got := capture(t)
	if err := lnotification.Send(client.Context(), note{iridiumlaravel.Message{Title: "Hi", Toast: true}}, &ada); err != nil {
		t.Fatal(err)
	}
	if sent := got.take(); !slices.Equal(sent, []string{fmt.Sprintf("user %d: notify", ada.ID)}) {
		t.Errorf("sent %q", sent)
	}
	if inboxed := inbox(t, client, ada); len(inboxed) != 0 {
		t.Errorf("a toast went to the inbox: %q", inboxed)
	}
}

func TestAMessageSaysWhatAndWhere(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "Ada")
	for name, m := range map[string]iridiumlaravel.Message{
		"nowhere":  {Title: "Hi"},
		"untitled": {Inbox: true},
		"odd type": {Title: "Hi", Inbox: true, Type: "shout"},
	} {
		if err := lnotification.Send(client.Context(), note{m}, &ada); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	if got := inbox(t, client, ada); len(got) != 0 {
		t.Errorf("Ada's inbox: %q", got)
	}
}

// Iridium code persists in a context that carries the app: a request's, or
// the app's Context in a job.
func TestIridiumCodePersistsWithTheAppsContext(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "Ada")
	if err := inotification.New("Without the app").Persist(client.Context(), iridiumUser(ada)); !errors.Is(err, inotification.ErrPersistedNotificationsDisabled) {
		t.Errorf("Persist without the app's context: %v", err)
	}
	if err := inotification.New("With it").Warning().Persist(served.App().Context(client.Context()), iridiumUser(ada)); err != nil {
		t.Fatal(err)
	}
	if got := inbox(t, client, ada); !slices.Equal(got, []string{"warning: With it"}) {
		t.Errorf("Ada's inbox: %q", got)
	}
}

// iridiumUser is a user of the panels known by ID.
type iridiumUser User

func (u iridiumUser) GetID() string { return strconv.FormatInt(u.ID, 10) }

func TestABatchTellsWhoStartedItHowItEnded(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "Ada")
	ctx := client.Context()
	got := capture(t)

	_, err := iridiumlaravel.DispatchBatch(ctx, "Stamp", []any{stamp{Name: "a"}, stamp{Name: "b"}}, iridiumlaravel.Done{
		UserID: strconv.FormatInt(ada.ID, 10), Title: "Stamped 2", Refresh: []string{"stamped"},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.AssertDatabaseCount("stamps", 2)
	if inboxed := inbox(t, client, ada); !slices.Equal(inboxed, []string{"success: Stamped 2"}) {
		t.Errorf("Ada's inbox: %q", inboxed)
	}
	sent := got.take()
	for _, want := range []string{"refresh stamps", "refresh stamped", fmt.Sprintf("user %d: notify", ada.ID)} {
		if !slices.Contains(sent, want) {
			t.Errorf("didn't send %q: %q", want, sent)
		}
	}
	if n := countOf(sent, "refresh stamps"); n != 2 {
		t.Errorf("Progress refreshed stamps %d times for 2 jobs: %q", n, sent)
	}

	// The sync queue runs the batch at once, and returns its failure.
	_, _ = iridiumlaravel.DispatchBatch(ctx, "Stamp again", []any{stamp{Fail: true}}, iridiumlaravel.Done{
		UserID: strconv.FormatInt(ada.ID, 10), Title: "Never", Refresh: []string{"stamped"},
	})
	if inboxed := inbox(t, client, ada); !slices.Contains(inboxed, "danger: Stamp again failed") || slices.Contains(inboxed, "success: Never") {
		t.Errorf("Ada's inbox after a failed batch: %q", inboxed)
	}
	if sent := got.take(); !slices.Contains(sent, "refresh stamped") {
		t.Errorf("a failed batch didn't refresh: %q", sent)
	}
}

func countOf(list []string, s string) int {
	n := 0
	for _, item := range list {
		if item == s {
			n++
		}
	}
	return n
}

func TestAWorkflowTellsWhoStartedItHowItEnded(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "Ada")
	ctx := client.Context()
	got := capture(t)

	if _, err := iridiumlaravel.StartWorkflow(ctx, flow{}, iridiumlaravel.Done{UserID: strconv.FormatInt(ada.ID, 10), Title: "Flowed", Refresh: []string{"flows"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := iridiumlaravel.StartWorkflow(ctx, flow{Fail: true}, iridiumlaravel.Done{UserID: strconv.FormatInt(ada.ID, 10), Title: "Never", Failed: "The flow broke"}); err != nil {
		t.Fatal(err)
	}
	work(t, client)
	if inboxed := inbox(t, client, ada); !slices.Equal(inboxed, []string{"success: Flowed", "danger: The flow broke"}) {
		t.Errorf("Ada's inbox: %q", inboxed)
	}
	if sent := got.take(); !slices.Contains(sent, "refresh flows") {
		t.Errorf("didn't refresh flows: %q", sent)
	}
}

// postgresURL names a PostgreSQL server, as for laraveldriver's tests.
const postgresURL = "LARAVELDRIVER_POSTGRES_URL"

// onDatabases runs test with runs kept in the database: on SQLite, and on
// PostgreSQL when postgresURL names a server.
func onDatabases(t *testing.T, test func(t *testing.T, client *laraveltest.Client)) {
	t.Run("SQLite", func(t *testing.T) {
		client := serve(t, laraveltest.Env(map[string]string{"WORKFLOW_STORE": "database"}))
		limitStrings(t, client)
		test(t, client)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		server := os.Getenv(postgresURL)
		if server == "" {
			t.Skipf("set %s to run it on PostgreSQL", postgresURL)
		}
		test(t, serve(t, laraveltest.Env(map[string]string{"WORKFLOW_STORE": "database", "DATABASE_URL": server})))
	})
}

// limitStrings makes SQLite, which keeps a string of any length in a string
// column, refuse one past the column's 255 characters as PostgreSQL and
// MySQL do.
func limitStrings(t *testing.T, client *laraveltest.Client) {
	t.Helper()
	ctx := client.Context()
	conn := db.From(ctx)
	tables, err := conn.Schema().Tables(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		columns, err := conn.Schema().Columns(ctx, table.Name)
		if err != nil {
			t.Fatal(err)
		}
		for _, column := range columns {
			if column.Type != "varchar" {
				continue
			}
			for _, write := range []string{"insert", "update"} {
				if _, err := conn.Exec(ctx, fmt.Sprintf(`create trigger "limit_%[1]s_%[2]s_%[3]s" before %[3]s on "%[1]s"
					when length(new."%[2]s") > 255 begin select raise(abort, '%[1]s.%[2]s: value too long'); end`,
					table.Name, column.Name, write)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestAWorkflowsDoneHasNoLengthLimit(t *testing.T) {
	onDatabases(t, func(t *testing.T, client *laraveltest.Client) {
		ada := createUser(t, client, "Ada")
		ctx := client.Context()
		got := capture(t)
		done := iridiumlaravel.Done{
			UserID: strconv.FormatInt(ada.ID, 10),
			Title:  "Published " + strings.Repeat("é", 200),
			// Cut inside its last character, as slicing a string can.
			Failed: ("Couldn't publish " + strings.Repeat("é", 200))[:400],
		}
		refreshes := []string{}
		for i := range 40 {
			done.Refresh = append(done.Refresh, fmt.Sprintf("posts-by-%d", i))
			refreshes = append(refreshes, "refresh "+done.Refresh[i])
		}
		start := func(wf any) workflow.RunID {
			t.Helper()
			id, err := iridiumlaravel.StartWorkflow(ctx, wf, done)
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		// told checks that the end of a run told Ada want, and refreshed each
		// of done's components, once.
		told := func(want string) {
			t.Helper()
			if inboxed := inbox(t, client, ada); !slices.Equal(inboxed, []string{want}) {
				t.Errorf("Ada's inbox: %q, want %q", inboxed, want)
			}
			if _, err := db.Table(iridiumlaravel.NotificationsTable).Delete(ctx); err != nil {
				t.Fatal(err)
			}
			sent := slices.DeleteFunc(got.take(), func(s string) bool { return !strings.HasPrefix(s, "refresh ") })
			if !slices.Equal(sent, refreshes) {
				t.Errorf("sent %q, want %q", sent, refreshes)
			}
		}
		failed := "danger: " + strings.ToValidUTF8(done.Failed, "\uFFFD")

		start(flow{})
		told("success: " + done.Title)
		id := start(flow{Fail: true})
		told(failed)
		if retried, err := workflow.Retry(ctx, id); !retried || err != nil {
			t.Fatalf("Retry: %t, %v", retried, err)
		}
		told(failed)
		id = start(flow{Sleep: true})
		if inboxed := inbox(t, client, ada); len(inboxed) != 0 {
			t.Errorf("Ada's inbox while the run sleeps: %q", inboxed)
		}
		if cancelled, err := workflow.Cancel(ctx, id, "not needed"); !cancelled || err != nil {
			t.Fatalf("Cancel: %t, %v", cancelled, err)
		}
		told(failed)

		// The flow that parent's step starts inherits its context, and ends
		// first, but the Done isn't the flow's.
		start(parent{})
		told("success: " + done.Title)

		// Around the length that fits in an attribute.
		done, refreshes = iridiumlaravel.Done{UserID: done.UserID}, []string{}
		untitled, err := json.Marshal(done)
		if err != nil {
			t.Fatal(err)
		}
		for length := 254; length <= 257; length++ {
			done.Title = strings.Repeat("a", length-len(untitled))
			start(flow{})
			told("success: " + done.Title)
		}
	})
}

func TestATitleHasNoLengthLimit(t *testing.T) {
	onDatabases(t, func(t *testing.T, client *laraveltest.Client) {
		ada := createUser(t, client, "Ada")
		ctx := client.Context()
		title := strings.Repeat("Published posts. ", 20)
		done := iridiumlaravel.Done{UserID: strconv.FormatInt(ada.ID, 10), Title: title}
		for how, send := range map[string]func() error{
			"a notification": func() error {
				return lnotification.Send(ctx, note{iridiumlaravel.Message{Title: title, Type: "success", Inbox: true}}, &ada)
			},
			"a batch": func() error {
				_, err := iridiumlaravel.DispatchBatch(ctx, "Stamp", []any{stamp{Name: "a"}}, done)
				return err
			},
			"a workflow": func() error {
				_, err := iridiumlaravel.StartWorkflow(ctx, flow{}, done)
				return err
			},
		} {
			if err := send(); err != nil {
				t.Errorf("%s: %v", how, err)
			}
			if inboxed := inbox(t, client, ada); !slices.Equal(inboxed, []string{"success: " + title}) {
				t.Errorf("Ada's inbox after %s: %q", how, inboxed)
			}
			if _, err := db.Table(iridiumlaravel.NotificationsTable).Delete(ctx); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// A run started by an earlier version of the plugin may end long after an
// upgrade: what it kept still tells its user.
func TestAWorkflowStartedBeforeAnUpgradeStillTellsItsUser(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "Ada")
	got := capture(t)
	kept := fmt.Sprintf(`{"user_id":"%d","title":"Flowed","failed":"The flow broke","refresh":["flows"]}`, ada.ID)
	for _, wf := range []flow{{}, {Fail: true}} {
		if _, err := workflow.Attribute("iridium.done", kept).Start(client.Context(), wf); err != nil {
			t.Fatal(err)
		}
	}
	if inboxed := inbox(t, client, ada); !slices.Equal(inboxed, []string{"success: Flowed", "danger: The flow broke"}) {
		t.Errorf("Ada's inbox: %q", inboxed)
	}
	if sent := got.take(); countOf(sent, "refresh flows") != 2 {
		t.Errorf("didn't refresh flows for both runs: %q", sent)
	}
}

// work runs what waits on the queue, if anything does.
func work(t *testing.T, client *laraveltest.Client) {
	t.Helper()
	waiting, err := db.Table("jobs").Count(client.Context())
	if err != nil || waiting == 0 {
		return
	}
	if res := client.Command("queue:work --stop-when-empty"); res.Err != nil {
		t.Fatalf("queue:work: %v\n%s", res.Err, res.Stderr)
	}
}

func TestFlagsAndTheCacheServeIridiumsCallbacks(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "Ada")
	browser := client.NewBrowser().ActingAs(&ada)

	exportsOn.set(false)
	browser.Get("/admin/_test/flag").AssertOK().AssertSee("exports false (fails false), gate false 404 (fails false), unknown fails true true")
	exportsOn.set(true)
	feature.Forget(client.Context(), exports)
	browser.Get("/admin/_test/flag").AssertOK().AssertSee("exports true (fails false), gate true 0 (fails false), unknown fails true true")

	browser.Get("/admin/_test/cached").AssertOK().AssertSee("answer 41 (fails false)")
	browser.Get("/admin/_test/cached").AssertOK().AssertSee("answer 41 (fails false)")
	client.Travel(2 * time.Minute)
	browser.Get("/admin/_test/cached?fail").AssertOK().AssertSee("answer 0 (fails true)")
}

// On a real queue the work waits for a worker, and the batch's callbacks and
// the workflow's Done travel with it.
func TestQueuedWorkTellsItsUserOnceAWorkerHasRunIt(t *testing.T) {
	client := serve(t, laraveltest.Queue("database"))
	ada := createUser(t, client, "Ada")
	ctx := client.Context()

	if _, err := iridiumlaravel.DispatchBatch(ctx, "Stamp", []any{stamp{Name: "a"}}, iridiumlaravel.Done{UserID: strconv.FormatInt(ada.ID, 10), Title: "Stamped"}); err != nil {
		t.Fatal(err)
	}
	if _, err := iridiumlaravel.DispatchBatch(ctx, "Break", []any{stamp{Fail: true}}, iridiumlaravel.Done{UserID: strconv.FormatInt(ada.ID, 10), Title: "Never"}); err != nil {
		t.Fatal(err)
	}
	if _, err := iridiumlaravel.StartWorkflow(ctx, flow{}, iridiumlaravel.Done{UserID: strconv.FormatInt(ada.ID, 10), Title: "Flowed"}); err != nil {
		t.Fatal(err)
	}
	if got := inbox(t, client, ada); len(got) != 0 {
		t.Fatalf("Ada was told before a worker ran it: %q", got)
	}
	work(t, client)
	got := inbox(t, client, ada)
	slices.Sort(got)
	if want := []string{"danger: Break failed", "success: Flowed", "success: Stamped"}; !slices.Equal(got, want) {
		t.Errorf("Ada's inbox: %q, want %q", got, want)
	}
}
