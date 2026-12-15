package laravelrules

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/context/ctxrules"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
)

// order is an Iridium form's model; storeOrder the app's form struct.
type order struct {
	Title  string
	Count  int64
	Note   *string
	Items  []orderItem
	Secret string
}

type orderItem struct{ Name string }

type storeOrder struct {
	Title string      `json:"title"`
	Count int         `json:"count"`
	Note  string      `json:"note"`
	Items []storeItem `json:"items"`
	Extra string      `json:"extra_field"`
}

type storeItem struct {
	Name string `json:"name"`
}

func (f *storeOrder) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Title, rule.Required, rule.Max(5)),
		rule.Field(&f.Count, rule.Max(3)),
		rule.Field(&f.Extra, rule.Max(1)),
	)
}

func (i *storeItem) Rules() validation.Rules {
	return validation.For(i, rule.Field(&i.Name, rule.Required, rule.Max(3)))
}

func TestCopyByNameFillsTheFormStruct(t *testing.T) {
	note := "remember"
	m := order{Title: "t", Count: 7, Note: &note, Items: []orderItem{{Name: "a"}, {Name: "b"}}, Secret: "kept out"}
	var f storeOrder
	copyByName(reflect.ValueOf(&f).Elem(), reflect.ValueOf(&m).Elem())
	want := storeOrder{Title: "t", Count: 7, Note: "remember", Items: []storeItem{{Name: "a"}, {Name: "b"}}}
	if !reflect.DeepEqual(f, want) {
		t.Errorf("copied %+v, want %+v", f, want)
	}

	// A value goes into a pointer too, and nil stays nothing.
	var back struct {
		Title *string
		Note  *string
	}
	copyByName(reflect.ValueOf(&back).Elem(), reflect.ValueOf(&order{Title: "t"}).Elem())
	if back.Title == nil || *back.Title != "t" || back.Note != nil {
		t.Errorf("copied %+v", back)
	}
}

func TestGoPathFollowsJSONNames(t *testing.T) {
	type embedded struct {
		Slug string `json:"slug"`
	}
	type withEmbedded struct {
		embedded
		Items []storeItem `json:"items"`
	}
	for key, want := range map[string]string{
		"title":        "Title",
		"items.1.name": "Items[1].Name",
		"extra_field":  "Extra",
		"unknown.0.x":  "unknown.0.x",
	} {
		if got := goPath(reflect.TypeFor[storeOrder](), key); got != want {
			t.Errorf("goPath(%q) = %q, want %q", key, got, want)
		}
	}
	if got := goPath(reflect.TypeFor[withEmbedded](), "slug"); got != "Slug" {
		t.Errorf("an embedded field's path is %q", got)
	}
}

func noPrepare(*storeOrder) error { return nil }

// run is a Form's messages for m, as its Rule and Rest see them.
func run[M, F any](ctx context.Context, v *Form[M, F], m *M, prepare func(*F) error) (map[string][]string, error) {
	f, err := v.fillFrom(m, prepare)
	if err != nil {
		return nil, err
	}
	return check(ctx, f)
}

// Laravel's messages are keyed by the Go path of the Iridium field each is
// for; one for a field the model hasn't keeps its own path, which no Iridium
// field owns, so Rest shows it.
func TestFormKeysLaravelsMessagesByIridiumsPaths(t *testing.T) {
	v := For[order, storeOrder]()
	m := order{Title: "far too long", Count: 9, Items: []orderItem{{Name: "ok"}, {Name: "too long"}}}
	got, err := run(context.Background(), v, &m, noPrepare)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"Title":         {"The title field must not be greater than 5 characters."},
		"Count":         {"The count field must not be greater than 3."},
		"Items[1].Name": {"The items.1.name field must not be greater than 3 characters."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("messages %v, want %v", got, want)
	}

	// Map fills a field of another name: its message keeps the form
	// struct's path.
	v = For[order, storeOrder](Map(func(m *order, f *storeOrder) { f.Extra = m.Secret }))
	m = order{Title: "fine", Secret: "too long", Items: []orderItem{{Name: "ok"}}}
	if got, err := run(context.Background(), v, &m, noPrepare); err != nil || len(got["Extra"]) != 1 || len(got) != 1 {
		t.Errorf("a mapped field's messages: %v, %v", got, err)
	}

	v = For[order, storeOrder]()
	m = order{Title: "fine", Items: []orderItem{{Name: "ok"}}}
	if got, err := run(context.Background(), v, &m, noPrepare); err != nil || len(got) != 0 {
		t.Errorf("a valid order: %v, %v", got, err)
	}
	stop := errors.New("no record")
	if _, err := run(context.Background(), v, &m, func(*storeOrder) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("a failing Prepare returned %v", err)
	}
}

// The submitted values are read into the model by their Go paths.
func TestReadValuesFillsTheModelByPath(t *testing.T) {
	var m order
	readValues(reflect.ValueOf(&m).Elem(), url.Values{
		"Title":                {"t"},
		"Count":                {"7"},
		"Note":                 {"remember"},
		"Items[1].Name":        {"b"},
		"Items[0].Name":        {"a"},
		"Secret":               {""},
		"Unknown":              {"x"},
		"Count[0]":             {"8"},
		"Items[x].Name":        {"y"},
		"Items[99999999].Name": {"far"},
	})
	if m.Title != "t" || m.Count != 7 || m.Note == nil || *m.Note != "remember" || m.Secret != "" {
		t.Errorf("read %+v", m)
	}
	if !reflect.DeepEqual(m.Items, []orderItem{{Name: "a"}, {Name: "b"}}) {
		t.Errorf("read rows %+v", m.Items)
	}
}

// Rest stops a valid form with the messages no field showed, and with
// Authorize, a denial's message.
func TestRestHaltsWithWhatNoFieldShowed(t *testing.T) {
	submit := func(values url.Values) *ctxform.FormSubmit[order] {
		ctx := &ctxform.FormSubmit[order]{}
		ctx.SetFormValuesOverride(values)
		return ctx
	}
	v := For[order, storeOrder](Map(func(m *order, f *storeOrder) { f.Extra = m.Secret }))
	if err := v.Rest(submit(url.Values{"Title": {"fine"}, "Secret": {"too long"}})); err == nil || !strings.Contains(err.Error(), "extra field") {
		t.Errorf("a message no field shows: %v", err)
	}
	if err := v.Rest(submit(url.Values{"Title": {"fine"}})); err != nil {
		t.Errorf("a valid form: %v", err)
	}
}

// guarded is a form struct with an Authorize method.
type guarded struct {
	Title string `json:"title"`
	allow bool
}

func (g *guarded) Rules() validation.Rules {
	return validation.For(g, rule.Field(&g.Title, rule.Required))
}

func (g *guarded) Authorize(*web.Request) error {
	if !g.allow {
		return auth.Deny("Only editors may change this.")
	}
	return nil
}

func TestAuthorizeRunsTheFormsAuthorize(t *testing.T) {
	if err := authorize(context.Background(), &guarded{}); err == nil || !strings.Contains(err.Error(), "only the plugin's routes") {
		t.Errorf("without Laravel's request, Authorize returned %v", err)
	}
	// What the plugin's routes carry.
	ctx := withWebRequest(t)
	if _, denied := errors.AsType[*auth.Denial](authorize(ctx, &guarded{})); !denied {
		t.Error("a refused form wasn't denied")
	}
	if err := authorize(ctx, &guarded{allow: true}); err != nil {
		t.Errorf("an allowed form returned %v", err)
	}
}

func TestForRefusesWhatItCantRun(t *testing.T) {
	type noRules struct{ Title string }
	for name, build := range map[string]func(){
		"a form struct without Rules()": func() { For[order, noRules]() },
		"another form's option":         func() { For[order, storeOrder](Map(func(*order, *guarded) {})) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s didn't panic", name)
				}
			}()
			build()
		}()
	}
}

// article is a Laravel model for the database rules.
type article struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Views     int       `json:"views"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

var articlesTable = db.Migration{Name: "2026_01_01_000000_create_articles_table", Run: func(ctx context.Context) error {
	return schema.Create(ctx, "articles", func(table *schema.Blueprint) {
		table.ID()
		table.String("title")
		table.Integer("views").Default(0)
		table.Timestamps()
	})
}}

func database(t *testing.T) context.Context {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{Migrations: []db.Migration{articlesTable}, Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"APP_ENV": "testing", "DATABASE_URL": "sqlite:storage/test.sqlite"}),
		laraveltest.RefreshDatabase)
	return client.Context()
}

// storeArticle is the app's form struct, ignoring the record it edits.
type storeArticle struct {
	Title   string `json:"title"`
	editing *article
}

func (f *storeArticle) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Title, rule.Required, model.Unique[article]().Ignore(f.editing)))
}

func TestUniqueIgnoresTheRecordPrepareSets(t *testing.T) {
	ctx := database(t)
	stored := article{Title: "Taken"}
	if err := model.Create(ctx, &stored); err != nil {
		t.Fatal(err)
	}
	v := For[article, storeArticle]()
	create := article{Title: "Taken"}
	if got, err := run(ctx, v, &create, func(*storeArticle) error { return nil }); err != nil || len(got["Title"]) != 1 {
		t.Errorf("a new article with a taken title: %v, %v", got, err)
	}
	edit := stored
	if got, err := run(ctx, v, &edit, func(f *storeArticle) error { f.editing = &stored; return nil }); err != nil || len(got) != 0 {
		t.Errorf("editing the article that has the title: %v, %v", got, err)
	}
}

// fieldContext is the context a rule gets: the request, and labels.
type fieldContext struct {
	ctxrules.ICtxRule
	request *http.Request
}

func (f fieldContext) GetRequest() *http.Request { return f.request }

func (fieldContext) FieldLabel(path string) (string, bool) {
	return map[string]string{"Title": "Headline", "Views": "Views"}[path], true
}

func ruleContext(ctx context.Context) fieldContext {
	return fieldContext{request: httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)}
}

func TestCheckUsesTheModelFieldsTypeAndColumn(t *testing.T) {
	ctx := database(t)
	if err := model.Create(ctx, &article{Title: "Taken"}); err != nil {
		t.Fatal(err)
	}
	views := Check[article]("Views", rule.Required, rule.Max(3))
	title := Check[article]("Title", rule.Max(5), model.Unique[article]())
	for _, c := range []struct {
		rule  func(ctxrules.ICtxRule, []string) error
		value []string
		want  string
	}{
		{views.ValidationCallback, []string{"2"}, ""},
		{views.ValidationCallback, []string{"12"}, "The Views field must not be greater than 3."},
		{views.ValidationCallback, []string{""}, "The Views field is required."},
		{views.ValidationCallback, []string{"twelve"}, ""}, // Iridium refuses what isn't a number
		{title.ValidationCallback, []string{"Fresh"}, ""},
		{title.ValidationCallback, []string{"Far too long"}, "The Headline field must not be greater than 5 characters."},
		{title.ValidationCallback, []string{"Taken"}, "The Headline has already been taken."},
	} {
		err := c.rule(ruleContext(ctx), c.value)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%q: %q, want %q", c.value, got, c.want)
		}
	}
}

func TestCheckPanicsOnAFieldTheModelHasnt(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("Check on a missing field didn't panic")
		}
	}()
	Check[article]("Headline")
}

func TestTypedReadsSubmittedText(t *testing.T) {
	for _, c := range []struct {
		t     reflect.Type
		value []string
		want  any
	}{
		{reflect.TypeFor[int64](), []string{"42"}, int64(42)},
		{reflect.TypeFor[*int](), []string{"7"}, 7},
		{reflect.TypeFor[bool](), []string{"on"}, true},
		{reflect.TypeFor[float64](), []string{"2.5"}, 2.5},
		{reflect.TypeFor[[]string](), []string{"a", "b"}, []string{"a", "b"}},
		{reflect.TypeFor[time.Time](), []string{"2026-12-10"}, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)},
	} {
		v, present, err := typed(c.t, c.value)
		if err != nil || !present {
			t.Errorf("%s from %q: %v", c.t, c.value, err)
			continue
		}
		got := v.Interface()
		if v.Kind() == reflect.Pointer {
			got = v.Elem().Interface()
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s from %q = %v, want %v", c.t, c.value, got, c.want)
		}
	}
	if _, present, _ := typed(reflect.TypeFor[string](), []string{""}); present {
		t.Error("an empty submission is present")
	}
}

// withWebRequest is a context carrying Laravel's request, as the plugin's
// routes give it to Iridium.
func withWebRequest(t *testing.T) context.Context {
	t.Helper()
	r := web.NewRequest(httptest.NewRequest(http.MethodPost, "/admin/post/1/edit", nil))
	return iridiumlaravel.WithWebRequest(context.Background(), r)
}
