package laravelrules

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/goiridium/iridium/core/form"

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

// status is a named type, which Iridium doesn't decode itself.
type status string

// reading is a model with types Iridium decodes only through readableType.
type reading struct {
	Status   status
	Statuses []status
	Level    *int8
	At       time.Time
	Code     code
}

// code has an UnmarshalText method.
type code struct{ text string }

func (c *code) UnmarshalText(text []byte) error {
	if string(text) == "bad" {
		return errors.New("not a code")
	}
	c.text = strings.ToUpper(string(text))
	return nil
}

// fakeReader reads the submitted text as Iridium would for the types
// readableType asks for, and records each read.
func fakeReader(values url.Values, reads map[string]reflect.Type) reader {
	return func(path string, typ reflect.Type) (any, error) {
		reads[path] = typ
		text := values[path]
		switch typ {
		case reflect.TypeFor[string]():
			return text[0], nil
		case reflect.TypeFor[int64]():
			if text[0] == "refused" {
				return nil, &form.FieldValidationError{Field: path, Messages: []string{"not a number"}}
			}
			return int64(len(text[0])), nil
		case reflect.TypeFor[*string]():
			return &text[0], nil
		case reflect.TypeFor[*int8]():
			n := int8(len(text[0]))
			return &n, nil
		case reflect.TypeFor[[]string]():
			return text, nil
		case reflect.TypeFor[time.Time]():
			return time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), nil
		}
		return nil, errors.New("no field there")
	}
}

// fakeSource reads with fakeReader, on a form with a field at every path.
func fakeSource(values url.Values, reads map[string]reflect.Type) source {
	return source{read: fakeReader(values, reads), present: everywhere}
}

func everywhere(string) (bool, error) { return true, nil }

// A path the form has no field at keeps the record's value (zero on a
// create form); a field the form has replaces it, from its top: an empty or
// refused value is zero, and a repeater's rows are the submitted ones. The
// record is left as it was, and an error other than errNoField fails.
func TestReadValuesKeepsTheRecordWhereTheFormHasNoField(t *testing.T) {
	note := "kept"
	record := &order{Title: "old", Count: 9, Note: &note, Items: []orderItem{{"a"}, {"b"}, {"c"}}, Secret: "s"}
	values := url.Values{
		"Title":         {""},
		"Count":         {"refused"},
		"Note":          {"stale"},
		"Secret":        {"from the state"},
		"Items[0].Name": {"x"},
	}
	onForm := map[string]bool{"Title": true, "Count": true, "Items[0].Name": true}
	read := fakeReader(values, map[string]reflect.Type{})
	src := source{
		read: func(path string, typ reflect.Type) (any, error) {
			if !onForm[path] {
				return nil, fmt.Errorf("%w: %s", errNoField, path)
			}
			return read(path, typ)
		},
		present: func(path string) (bool, error) { return onForm[path], nil },
	}
	m, err := readModel(values, record, src)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "" || m.Count != 0 || m.Note == nil || *m.Note != "kept" || m.Secret != "s" ||
		!reflect.DeepEqual(m.Items, []orderItem{{"x"}}) {
		t.Errorf("read %+v", m)
	}
	if m.Note == record.Note || record.Title != "old" || !reflect.DeepEqual(record.Items, []orderItem{{"a"}, {"b"}, {"c"}}) {
		t.Errorf("the record changed: %+v", record)
	}

	if m, err := readModel[order](values, nil, src); err != nil || m.Note != nil || m.Secret != "" {
		t.Errorf("on a create form: %+v, %v", m, err)
	}

	broken := errors.New("broken")
	src.present = func(string) (bool, error) { return false, broken }
	if _, err := readModel(values, record, src); !errors.Is(err, broken) {
		t.Errorf("a failing presence check: %v", err)
	}
}

// Iridium's reports of a path with no field are told from other failures.
func TestReportsNoField(t *testing.T) {
	for message, want := range map[string]bool{
		`[ASSERT FAILED] Get: no field found at path "../ID" on form. Check the path string.`: true,
		"could not find field: ID":                 true,
		"the repeater row does not exist: [3]":     true,
		"form model is unavailable":                false,
		"Get: 8 fields are already being resolved": false,
	} {
		if got := reportsNoField(message); got != want {
			t.Errorf("reportsNoField(%q) = %v", message, got)
		}
	}
	var err error
	func() {
		defer recoverNoField("ID", &err)
		panic(`[ASSERT FAILED] Get: no field found at path "ID"`)
	}()
	if !errors.Is(err, errNoField) {
		t.Errorf("the development panic: %v", err)
	}
	func() {
		defer recoverNoField("ID", &err)
		panic("something else")
	}()
	if err == nil || errors.Is(err, errNoField) {
		t.Errorf("another panic: %v", err)
	}
}

// The submitted values are read into the model by their Go paths, each as
// the type Iridium's field decodes; a value the field refuses, an empty one
// and a path the model lacks are left out.
func TestReadValuesFillsTheModelByPath(t *testing.T) {
	values := url.Values{
		"Title":                {"t"},
		"Count":                {"seven"},
		"Note":                 {"remember"},
		"Items[1].Name":        {"b"},
		"Items[0].Name":        {"a"},
		"Secret":               {""},
		"Unknown":              {"x"},
		"Count[0]":             {"8"},
		"Items[x].Name":        {"y"},
		"Items[99999999].Name": {"far"},
	}
	reads := map[string]reflect.Type{}
	m, err := readModel[order](values, nil, fakeSource(values, reads))
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "t" || m.Count != 5 || m.Note == nil || *m.Note != "remember" || m.Secret != "" {
		t.Errorf("read %+v", m)
	}
	if !reflect.DeepEqual(m.Items, []orderItem{{Name: "a"}, {Name: "b"}}) {
		t.Errorf("read rows %+v", m.Items)
	}
	if reads["Count"] != reflect.TypeFor[int64]() || reads["Note"] != reflect.TypeFor[*string]() {
		t.Errorf("read as %v", reads)
	}
	if _, read := reads["Secret"]; read {
		t.Error("an empty value was read")
	}

	refused := url.Values{"Title": {"t"}, "Count": {"refused"}}
	if m, err := readModel[order](refused, nil, fakeSource(refused, map[string]reflect.Type{})); err != nil || m.Count != 0 {
		t.Errorf("a value the field refuses: %+v, %v", m, err)
	}
	missing := url.Values{"Title": {"t"}}
	failing := func(string, reflect.Type) (any, error) { return nil, errors.New("no field there") }
	if _, err := readModel[order](missing, nil, source{read: failing, present: everywhere}); err == nil || !strings.Contains(err.Error(), "reading Title") {
		t.Errorf("a field Iridium can't read: %v", err)
	}
}

// A named type is read as its kind's type and converted; a type with
// UnmarshalText as its text; a time as a time.
func TestReadValuesConvertsWhatIridiumDecodes(t *testing.T) {
	values := url.Values{
		"Status":   {"draft"},
		"Statuses": {"draft", "live"},
		"Level":    {"abc"},
		"At":       {"2026-12-14"},
		"Code":     {"ab"},
	}
	reads := map[string]reflect.Type{}
	m, err := readModel[reading](values, nil, fakeSource(values, reads))
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != "draft" || !reflect.DeepEqual(m.Statuses, []status{"draft", "live"}) || m.Level == nil || *m.Level != 3 ||
		!m.At.Equal(time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)) || m.Code.text != "AB" {
		t.Errorf("read %+v", m)
	}
	if reads["Status"] != reflect.TypeFor[string]() || reads["Statuses"] != reflect.TypeFor[[]string]() || reads["Code"] != reflect.TypeFor[string]() {
		t.Errorf("read as %v", reads)
	}
	bad := url.Values{"Code": {"bad"}}
	if _, err := readModel[reading](bad, nil, fakeSource(bad, map[string]reflect.Type{})); err == nil {
		t.Error("text UnmarshalText refuses was accepted")
	}
}

func TestReadableTypeRefusesWhatIridiumCantDecode(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[orderItem](),
		reflect.TypeFor[[]orderItem](),
		reflect.TypeFor[map[string]string](),
		reflect.TypeFor[[][]string](),
		reflect.TypeFor[*[]string](),
	} {
		if as, ok := readableType(typ); ok {
			t.Errorf("readableType(%s) = %s", typ, as)
		}
	}
}

// A Go path is a path in Iridium's form tree.
func TestTreePath(t *testing.T) {
	for goPath, want := range map[string]string{
		"Title":            "Title",
		"Items[1].Name":    "Items/[1]/Name",
		"Grid[0][2].Cells": "Grid/[0]/[2]/Cells",
	} {
		if got := treePath(goPath); got != want {
			t.Errorf("treePath(%q) = %q, want %q", goPath, got, want)
		}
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
	model := func(m order) func() (*order, error) {
		return func() (*order, error) { return &m, nil }
	}
	v := For[order, storeOrder](Map(func(m *order, f *storeOrder) { f.Extra = m.Secret }))
	if err := v.rest(submit(url.Values{"Title": {"fine"}, "Secret": {"too long"}}), model(order{Title: "fine", Secret: "too long"})); err == nil || !strings.Contains(err.Error(), "extra field") {
		t.Errorf("a message no field shows: %v", err)
	}
	if err := v.rest(submit(url.Values{"Title": {"fine"}}), model(order{Title: "fine"})); err != nil {
		t.Errorf("a valid form: %v", err)
	}
	stop := errors.New("no model")
	if err := v.rest(submit(url.Values{"Title": {"x"}}), func() (*order, error) { return nil, stop }); !errors.Is(err, stop) {
		t.Errorf("a model that can't be read: %v", err)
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
