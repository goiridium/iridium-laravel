package laraveldriver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/collections"
	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/enum"
	"github.com/goiridium/iridium/core/field"
	"github.com/goiridium/iridium/core/field/display"
	"github.com/goiridium/iridium/core/field/fields"
	"github.com/goiridium/iridium/core/field/layout/repeater"
	"github.com/goiridium/iridium/core/form"
	"github.com/goiridium/iridium/core/formstate"
	"github.com/goiridium/iridium/core/iridium"
	"github.com/goiridium/iridium/core/page/pages"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/network/middleware"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/iridiumtest"
	"github.com/goiridium/iridium-laravel/laraveldriver"
)

func saveArticle(ctx *ctxform.FormSubmit[Article]) error {
	_, err := ctx.Save()
	return err
}

// tagOptions offers the tags that visible keeps.
func tagOptions(visible func(context.Context, *model.Builder[Tag]) *model.Builder[Tag]) func(*ctxform.Field[Article]) ([]collections.Pair[string, string], error) {
	return func(ctx *ctxform.Field[Article]) ([]collections.Pair[string, string], error) {
		reqCtx := ctx.GetRequest().Context()
		tags, err := visible(reqCtx, model.Query[Tag]()).OrderBy("name").Get(reqCtx)
		options := make([]collections.Pair[string, string], len(tags))
		for i, tag := range tags {
			options[i] = collections.Option(strconv.FormatUint(uint64(tag.ID), 10), tag.Name)
		}
		return options, err
	}
}

func everyTag(_ context.Context, q *model.Builder[Tag]) *model.Builder[Tag] { return q }

// tagRows edits an article's tags as rows, each with a select of the tag.
func tagRows(visible func(context.Context, *model.Builder[Tag]) *model.Builder[Tag]) *form.FormDefinitionResolvable[Article] {
	return form.New[Article](laraveldriver.New[Article]().Saves[Tag]("Tags", visible)).ID("rows").
		Schema(
			fields.NewInput[Article]("Title"),
			repeater.NewRepeater[Article]("Tags").Deletable().Schema(
				fields.NewSelect[Article]("ID").Label("Tag").Required().OptionsFn(tagOptions(visible)),
			),
		).
		Action(saveArticle)
}

// tagPicks edits an article's tags with one select, which fills itself from
// them and puts those picked on the article.
func tagPicks() *form.FormDefinitionResolvable[Article] {
	return form.New[Article](laraveldriver.New[Article]().Saves[Tag]("Tags")).ID("picks").
		Schema(
			fields.NewInput[Article]("Title"),
			fields.NewSelect[Article]("TagIDs").Label("Tags").Nullable().Multiple().OptionsFn(tagOptions(everyTag)).
				Relationship(field.Relationship{Name: "Tags"}),
		).
		FillState(func(ctx *ctxform.FormSubmit[Article]) error {
			article, err := ctx.Record()
			if err != nil || article == nil {
				return err
			}
			ids := make([]string, len(article.Tags))
			for i, tag := range article.Tags {
				ids[i] = strconv.FormatUint(uint64(tag.ID), 10)
			}
			return ctx.SetStateValue("TagIDs", formstate.Present(ids...))
		}).
		Action(func(ctx *ctxform.FormSubmit[Article]) error {
			article, err := ctx.FormModel()
			if err != nil {
				return err
			}
			picked, _ := ctx.State().Get("TagIDs")
			article.Tags = nil
			for _, id := range picked.Values() {
				// A select with nothing picked submits "".
				if n, err := strconv.ParseUint(id, 10, 64); err == nil {
					article.Tags = append(article.Tags, Tag{ID: uint(n)})
				}
			}
			reqCtx := ctx.GetRequest().Context()
			if ctx.TargetID == "" {
				_, err = ctx.Driver.Create(reqCtx, article)
				return err
			}
			_, err = ctx.Driver.Update(driver.WithRelations(reqCtx, "Tags"), article)
			return err
		})
}

// shownTag shows a tag of an article that its FillModel reads without them.
func shownTag() *form.FormDefinitionResolvable[Article] {
	return form.New[Article](laraveldriver.New[Article]().Saves[Tag]("Tags")).ID("shown").
		FillModel(func(ctx *ctxform.FormSubmit[Article]) (*Article, error) {
			article, err := model.Query[Article]().Find(ctx.GetRequest().Context(), ctx.TargetID)
			return &article, err
		}).
		Schema(fields.NewInput[Article]("Title"), display.NewText[Article]("Tags[0].Name")).
		Action(saveArticle)
}

// articleForms is a panel with each form, to create an article or edit one.
func articleForms(mux *http.ServeMux, cfg *iconfig.IridiumConfig) (*iridium.IridiumApp, error) {
	var items []pages.IPanelItem
	for name, build := range map[string]func() *form.FormDefinitionResolvable[Article]{
		"rows":  func() *form.FormDefinitionResolvable[Article] { return tagRows(everyTag) },
		"guest": func() *form.FormDefinitionResolvable[Article] { return tagRows(visibleTags) },
		"picks": tagPicks,
		"shown": shownTag,
	} {
		items = append(items,
			pages.NewPanelFormPage[Article](name+" create", name+"/create", build()).Operation(enum.FormOperationCreate.String()),
			pages.NewPanelFormRecordPage[Article](name+" edit", name+"/{id}/edit", build()).Operation(enum.FormOperationEdit.String()),
		)
	}
	p := panel.New(mux).ID("admin").Path("admin").PanelItems(items...).
		Middleware(middleware.Recovery, middleware.SecurityHeaders, middleware.CSRF)
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(p), nil
}

// openForm is a form in a browser, as its page last showed it.
type openForm struct {
	t                 *testing.T
	client            *laraveltest.Client
	page, token, body string
}

func open(t *testing.T, client *laraveltest.Client, page string) *openForm {
	t.Helper()
	res := client.Get(page).AssertOK()
	return &openForm{t: t, client: client, page: page, token: res.Header.Get("X-CSRF-Token"), body: res.Body}
}

var (
	stateField = regexp.MustCompile(`name="` + form.StateFieldName + `" value="([^"]*)"`)
	itemID     = regexp.MustCompile(`data-repeater-item-id="([^"]+)"`)
)

// send posts the form with values to its route, live or action, as htmx
// does.
func (f *openForm) send(route string, values url.Values, commands ...formstate.StructuralCommand) {
	f.t.Helper()
	state := stateField.FindStringSubmatch(f.body)
	to := regexp.MustCompile(`hx-post="([^"]*/form/` + route + `[^"]*)"`).FindStringSubmatch(f.body)
	if state == nil || to == nil {
		f.t.Fatalf("no %s form at %s:\n%s", route, f.page, f.body)
	}
	meta := formstate.SubmissionMeta{Version: formstate.SubmissionMetaProtocolVersion, Commands: commands}
	posted := url.Values{form.StateFieldName: {html.UnescapeString(state[1])}}
	for name, value := range values {
		posted[name] = value
		meta.Touched = append(meta.Touched, name)
	}
	encoded, err := json.Marshal(meta)
	must(f.t, err)
	posted.Set(form.MetaFieldName, string(encoded))
	res := f.client.WithHeader("HX-Request", "true").
		WithHeader("HX-Current-URL", "http://localhost"+f.page).
		WithHeader("X-Iridium-Field", "Tags").
		WithHeader("X-CSRF-Token", f.token).
		Post(html.UnescapeString(to[1]), posted)
	if res.Status != http.StatusOK {
		f.t.Fatalf("%s of %s with %v: %d\n%s", route, f.page, values, res.Status, res.Body)
	}
	f.body = res.Body
}

// Iridium has no field that picks related records, so a form edits an
// article's tags with a repeater or with a select of its own.
func TestFormsSaveManyToMany(t *testing.T) {
	client := iridiumtest.New(t, laravel.Options{Packages: []laravel.Package{iridiumlaravel.New(articleForms)}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite:storage/test.sqlite"}))
	conn := db.From(client.Context())
	tags, _ := library(t, conn)
	news, golang, hidden := tags[0].ID, tags[1].ID, tags[2].ID
	ctx := client.Context()
	article := Article{Title: "First"}
	must(t, model.Create(ctx, &article))
	must(t, model.AttachTo(ctx, &article, "tags", news, golang))
	edit := func(form string) string { return fmt.Sprintf("/admin/%s/%d/edit", form, article.ID) }
	expect := func(what, title string, want ...uint) {
		t.Helper()
		stored, err := model.Query[Article]().OrderByDesc("id").First(ctx)
		must(t, err)
		if got := linkedTags(t, conn, stored.ID); stored.Title != title || !slices.Equal(got, want) {
			t.Errorf("%s: the article %q has the tags %v, want %q with %v", what, stored.Title, got, title, want)
		}
		names, err := model.Query[Tag]().OrderBy("id").Pluck[string](ctx, "name")
		must(t, err)
		if !slices.Equal(names, []string{"news", "go", "hidden", "secret"}) {
			t.Errorf("%s: the tags are now %q", what, names)
		}
	}
	add := formstate.StructuralCommand{Type: formstate.StructuralCommandAdd, Path: "Tags"}

	open(t, client, edit("shown")).send("action", url.Values{"Title": {"Shown"}})
	expect("a form that read the article without its tags", "Shown", news, golang)

	rows := url.Values{"Title": {"Rows"}, "Tags[0].ID": {fmt.Sprint(news)}, "Tags[1].ID": {fmt.Sprint(golang)}}
	f := open(t, client, edit("rows"))
	f.send("live", rows, add)
	rows.Set("Tags[2].ID", fmt.Sprint(hidden))
	f.send("action", rows)
	expect("a row added", "Rows", news, golang, hidden)

	// A guest can't see the hidden tag: their form has no row for it.
	f = open(t, client, edit("guest"))
	if got := len(itemID.FindAllString(f.body, -1)); got != 2 {
		t.Errorf("a guest's form has %d rows, want the 2 tags they see", got)
	}
	f.send("action", url.Values{"Title": {"By a guest"}, "Tags[0].ID": {fmt.Sprint(news)}, "Tags[1].ID": {fmt.Sprint(golang)}})
	expect("saved by a guest", "By a guest", news, golang, hidden)

	f = open(t, client, edit("rows"))
	var remove []formstate.StructuralCommand
	for _, id := range itemID.FindAllStringSubmatch(f.body, -1) {
		remove = append(remove, formstate.StructuralCommand{Type: formstate.StructuralCommandRemove, Path: "Tags", ItemID: id[1]})
	}
	f.send("live", rows, remove...)
	f.send("action", url.Values{"Title": {"No rows"}})
	expect("every row removed", "No rows")

	open(t, client, edit("picks")).send("action", url.Values{"Title": {"Picks"}, "TagIDs": {fmt.Sprint(golang), fmt.Sprint(hidden)}})
	expect("two tags picked", "Picks", golang, hidden)
	open(t, client, edit("picks")).send("action", url.Values{"Title": {"No picks"}, "TagIDs": {""}})
	expect("no tag picked", "No picks")

	f = open(t, client, "/admin/rows/create")
	f.send("live", url.Values{"Title": {""}}, add)
	f.send("action", url.Values{"Title": {"New by rows"}, "Tags[0].ID": {fmt.Sprint(news)}})
	expect("created with a row", "New by rows", news)
	open(t, client, "/admin/picks/create").send("action", url.Values{"Title": {"New by picks"}, "TagIDs": {fmt.Sprint(golang)}})
	expect("created with a pick", "New by picks", golang)
}
