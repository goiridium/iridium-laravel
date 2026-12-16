package laravelrules_test

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/webtest"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/field/fields"
	"github.com/goiridium/iridium/core/form"
	"github.com/goiridium/iridium/core/formstate"
	"github.com/goiridium/iridium/core/iridium"
	"github.com/goiridium/iridium/core/page/pages"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/network/middleware"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/iridiumtest"
	"github.com/goiridium/iridium-laravel/laravelrules"
)

// invoice is the model of a form whose Number is live, and which opens with
// a customer and a project its rules refuse.
type invoice struct{ Number, Customer, Project string }

// saveInvoice is the invoice form's form struct. Its rules note each run, as
// a rule that queries the database would query.
type saveInvoice struct {
	Number   string `json:"number"`
	Customer string `json:"customer"`
	Project  string `json:"project"`
}

// ran are the fields whose rules have run, in order.
var ran []string

func (f *saveInvoice) Rules() validation.Rules {
	unknown := rule.Func(func(_ context.Context, field validation.Field) error {
		ran = append(ran, field.Path)
		if field.String() == "fine" {
			return nil
		}
		return field.Fail("The :attribute is unknown.")
	})
	return validation.For(f, rule.Field(&f.Number, unknown), rule.Field(&f.Customer, unknown), rule.Field(&f.Project, unknown))
}

// adminApp is a panel at /admin with the invoice form, at /admin/invoice.
func adminApp(mux *http.ServeMux, cfg *iconfig.IridiumConfig) (*iridium.IridiumApp, error) {
	check := laravelrules.For[invoice, saveInvoice]()
	invoices := form.New[invoice](nil).ID("invoice").
		FillModel(func(*ctxform.FormSubmit[invoice]) (*invoice, error) {
			return &invoice{Customer: "nobody", Project: "nothing"}, nil
		}).
		Schema(
			fields.NewInput[invoice]("Number").Live().Rules(check.Rule()),
			fields.NewInput[invoice]("Customer").Rules(check.Rule()),
			fields.NewInput[invoice]("Project").Rules(check.Rule()),
		).
		BeforeAction(check.Rest).
		Action(func(*ctxform.FormSubmit[invoice]) error { return nil })
	p := panel.New(mux).
		ID("admin").
		Path("admin").
		PanelItems(pages.NewPanelFormPage[invoice]("Invoice", "invoice", invoices)).
		Middleware(middleware.Recovery, middleware.SecurityHeaders, middleware.CSRF)
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(p), nil
}

var (
	stateField = regexp.MustCompile(`name="` + form.StateFieldName + `" value="([^"]*)"`)
	formAction = regexp.MustCompile(`hx-post="([^"]*/form/action[^"]*)"`)
)

// A live check runs the rules of the fields it checks, the ones the user has
// changed, and no others. A submit runs every rule once.
func TestALiveCheckRunsOnlyTheCheckedFieldsRules(t *testing.T) {
	client := iridiumtest.New(t, laravel.Options{Packages: []laravel.Package{iridiumlaravel.New(adminApp)}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite:storage/test.sqlite"}))
	page := client.Get("/admin/invoice").AssertOK()
	state, action := stateField.FindStringSubmatch(page.Body), formAction.FindStringSubmatch(page.Body)
	if state == nil || action == nil {
		t.Fatalf("no form on the page:\n%s", page.Body)
	}
	// post sends the form as htmx does, live when field names the one that
	// changed, and returns the fields whose rules ran.
	post := func(field string, number string, touched ...string) ([]string, *webtest.Response) {
		t.Helper()
		meta, err := json.Marshal(formstate.SubmissionMeta{Version: formstate.SubmissionMetaProtocolVersion, Touched: touched})
		if err != nil {
			t.Fatal(err)
		}
		to := html.UnescapeString(action[1])
		sender := client.WithHeader("HX-Request", "true").
			WithHeader("HX-Current-URL", "http://localhost/admin/invoice").
			WithHeader("X-CSRF-Token", page.Header.Get("X-CSRF-Token"))
		if field != "" {
			to = strings.Replace(to, "/form/action", "/form/live", 1)
			sender = sender.WithHeader("X-Iridium-Field", field)
		}
		ran = nil
		res := sender.Post(to, url.Values{
			form.StateFieldName: {html.UnescapeString(state[1])},
			form.MetaFieldName:  {string(meta)},
			"Number":            {number}, "Customer": {"nobody"}, "Project": {"nothing"},
		})
		slices.Sort(ran)
		return ran, res
	}
	const number, customer, project = "The number is unknown.", "The customer is unknown.", "The project is unknown."

	got, res := post("Number", "7", "Number")
	if want := []string{"number"}; !slices.Equal(got, want) {
		t.Errorf("a live check of one field ran the rules of %q, want %q", got, want)
	}
	res.AssertSee(number).AssertDontSee(customer).AssertDontSee(project)

	got, res = post("Number", "7", "Number", "Customer")
	if want := []string{"customer", "number"}; !slices.Equal(got, want) {
		t.Errorf("a live check of two fields ran the rules of %q, want %q", got, want)
	}
	res.AssertSee(number).AssertSee(customer).AssertDontSee(project)

	got, res = post("", "fine", "Number")
	if want := []string{"customer", "number", "project"}; !slices.Equal(got, want) {
		t.Errorf("a submit ran the rules of %q, want %q", got, want)
	}
	res.AssertDontSee(number).AssertSee(customer).AssertSee(project)
}
