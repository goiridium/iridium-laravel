package iridiumlaravel

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"go.laravel.com/auth"

	iauth "github.com/goiridium/iridium/bootstrap/auth"
	"github.com/goiridium/iridium/core/auth/user"
	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/context/ctxkeys"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/context/ctxtable"
)

// member is a Laravel user type that isn't Iridium's user: the panels see
// it as a *User[member].
type member struct {
	ID    int64
	Admin bool
}

func (m member) AuthIdentifier() string    { return strconv.FormatInt(m.ID, 10) }
func (m member) AuthPassword() string      { return "" }
func (m member) AuthRememberToken() string { return "" }

// staffer is a Laravel user type whose pointer is Iridium's user too.
type staffer struct{ ID int64 }

func (s staffer) AuthIdentifier() string    { return strconv.FormatInt(s.ID, 10) }
func (s staffer) AuthPassword() string      { return "" }
func (s staffer) AuthRememberToken() string { return "" }
func (s *staffer) GetID() string            { return strconv.FormatInt(s.ID, 10) }

// article is a record a policy decides about.
type article struct {
	ID       uint
	AuthorID int64
}

// editArticle is a policy's ability: admins and the article's author.
func editArticle(a *article) auth.Ability[member] {
	return func(_ context.Context, m *member) error {
		if m.Admin {
			return nil
		}
		return auth.Allow(m.ID == a.AuthorID)
	}
}

// requestAs is a request whose panels' user is u, as RequireUserAccount
// leaves it; nil for a guest.
func requestAs(u user.IUser) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/admin/articles", nil)
	if u != nil {
		r = r.WithContext(context.WithValue(r.Context(), ctxkeys.User, u))
	}
	return r
}

// guestContext is a page context whose request has no user, without
// Iridium's session store: ctx.User() finds no one.
type guestContext struct{ ctxbase.CustomContext }

func (g guestContext) GetRequest() *http.Request {
	return httptest.NewRequest(http.MethodGet, "/admin", nil)
}
func (g guestContext) User() (user.IUser, bool)       { return nil, false }
func (g guestContext) GetWriter() http.ResponseWriter { return httptest.NewRecorder() }

// logs captures what the helpers log during a test.
func logs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buffer
}

func page(u user.IUser) *ctxpanel.PanelPage {
	return ctxpanel.NewPanelPageContext(requestAs(u), httptest.NewRecorder())
}

func TestAllowsAsksTheAbilityAboutThePanelsUser(t *testing.T) {
	logged := logs(t)
	ada, bob := &member{ID: 1}, &member{ID: 2}
	own := &article{ID: 7, AuthorID: 1}

	if !allowed(Allows(page(&User[member]{Model: ada}), editArticle(own))) {
		t.Error("the author was refused")
	}
	if allowed(Allows(page(&User[member]{Model: bob}), editArticle(own))) {
		t.Error("another user was allowed")
	}
	if !allowed(Allows(page(&User[member]{Model: &member{ID: 3, Admin: true}}), editArticle(own))) {
		t.Error("an admin was refused")
	}
	// A user type whose pointer is Iridium's user reaches the ability as itself.
	var got *staffer
	staff := &staffer{ID: 4}
	if !allowed(Allows(page(staff), auth.Ability[staffer](func(_ context.Context, s *staffer) error { got = s; return nil }))) || got != staff {
		t.Errorf("the ability got %v, want the panels' user %v", got, staff)
	}
	if logged.Len() != 0 {
		t.Errorf("denials were logged:\n%s", logged)
	}
}

func TestAllowsRefusesGuestsUnlessTheAbilityTakesThem(t *testing.T) {
	ran := false
	members := auth.Ability[member](func(context.Context, *member) error { ran = true; return nil })
	if allowed(Allows(guestContext{}, members)) || ran {
		t.Errorf("a guest was allowed, or the ability ran (%v)", ran)
	}
	var seen *member = &member{}
	anyone := auth.GuestAbility[member](func(_ context.Context, m *member) error { seen = m; return nil })
	if !allowed(Allows(guestContext{}, anyone)) || seen != nil {
		t.Errorf("a guest ability refused a guest, or got %v", seen)
	}
}

// allowed reports whether an access check allowed, without an error.
func allowed(answer iauth.Response, err error) bool { return err == nil && answer.Allowed }

// An ability that fails, or panics, is the check's error, with a denial.
func TestAllowsReturnsWhatFails(t *testing.T) {
	cases := map[string]struct {
		user    user.IUser
		ability auth.Ability[member]
		err     string
	}{
		"an error": {
			user:    &User[member]{Model: &member{ID: 1}},
			ability: func(context.Context, *member) error { return errors.New("database is down") },
			err:     "database is down",
		},
		"a panic": {
			user:    &User[member]{Model: &member{ID: 1}},
			ability: func(context.Context, *member) error { panic("nil map") },
			err:     "nil map",
		},
		"a user of another type": {
			user:    &staffer{ID: 1},
			ability: func(context.Context, *member) error { return nil },
			err:     "takes a *iridiumlaravel.member",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			answer, err := Allows(page(c.user), c.ability)
			if answer.Allowed || err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%+v, %v; want a denial and an error saying %q", answer, err, c.err)
			}
		})
	}
	// A policy's function that panics making the ability fails too.
	broken := func(*article) auth.Ability[member] { panic("policy bug") }
	ctx := &ctxtable.TableRowAction[article]{Context: ctxbase.NewContext(requestAs(&User[member]{Model: &member{ID: 1}}), httptest.NewRecorder()), Model: &article{}}
	if answer, err := Row(broken)(ctx); answer.Allowed || err == nil || !strings.Contains(err.Error(), "policy bug") {
		t.Errorf("a panicking policy: %+v, %v", answer, err)
	}
	// So does a selection with a record whose ability fails.
	failing := func(*article) auth.Ability[member] {
		return func(context.Context, *member) error { return errors.New("database is down") }
	}
	bulk := &ctxtable.TableBulkAction[article]{Context: ctxbase.NewContext(requestAs(&User[member]{Model: &member{ID: 1}}), httptest.NewRecorder()), Models: []article{{}}}
	if answer, err := Bulk(failing)(bulk); answer.Allowed || err == nil {
		t.Errorf("a failing bulk check: %+v, %v", answer, err)
	}
}

func TestPageAndForAreCallbacks(t *testing.T) {
	admins := auth.Ability[member](func(_ context.Context, m *member) error { return auth.Allow(m.Admin) })
	if !allowed(Page(admins)(page(&User[member]{Model: &member{Admin: true}}))) || allowed(Page(admins)(page(&User[member]{Model: &member{}}))) {
		t.Error("Page doesn't follow the ability")
	}
	table := &ctxtable.Table[article]{}
	table.Context = ctxbase.NewContext(requestAs(&User[member]{Model: &member{Admin: true}}), httptest.NewRecorder())
	if !allowed(For[*ctxtable.Table[article]](admins)(table)) {
		t.Error("For refused an admin")
	}
}

func TestRecordRowAndBulkPassTheRecords(t *testing.T) {
	bob := &User[member]{Model: &member{ID: 2}}
	own, other := article{ID: 1, AuthorID: 2}, article{ID: 2, AuthorID: 1}

	record := func(a *article) *ctxpanel.PanelPageRecord[article] {
		return ctxpanel.NewPanelPageRecordContext(requestAs(bob), httptest.NewRecorder(), a)
	}
	if !allowed(Record(editArticle)(record(&own))) || allowed(Record(editArticle)(record(&other))) {
		t.Error("Record doesn't follow the page's record")
	}
	if allowed(Record(editArticle)(record(nil))) {
		t.Error("Record allowed a page without its record")
	}

	row := func(a *article) *ctxtable.TableRowAction[article] {
		return &ctxtable.TableRowAction[article]{Context: ctxbase.NewContext(requestAs(bob), httptest.NewRecorder()), Model: a}
	}
	if !allowed(Row(editArticle)(row(&own))) || allowed(Row(editArticle)(row(&other))) {
		t.Error("Row doesn't follow the row's record")
	}

	bulk := func(models ...article) *ctxtable.TableBulkAction[article] {
		return &ctxtable.TableBulkAction[article]{Context: ctxbase.NewContext(requestAs(bob), httptest.NewRecorder()), Models: models}
	}
	if !allowed(Bulk(editArticle)(bulk(own, own))) {
		t.Error("Bulk refused records the ability allows")
	}
	if allowed(Bulk(editArticle)(bulk(own, other))) {
		t.Error("Bulk allowed a selection with a refused record")
	}
	if allowed(Bulk(editArticle)(bulk())) {
		t.Error("Bulk allowed an empty selection")
	}
}

// A Laravel denial keeps its message and status in Iridium's answer.
func TestAllowsKeepsTheDenialsMessageAndStatus(t *testing.T) {
	u := page(&User[member]{Model: &member{ID: 1}})
	for name, c := range map[string]struct {
		denial  error
		status  int
		message string
	}{
		"deny":         {auth.Deny("Only editors."), 0, "Only editors."},
		"not found":    {auth.DenyAsNotFound(), http.StatusNotFound, ""},
		"other status": {auth.DenyWithStatus(http.StatusTooManyRequests, "Slow down."), http.StatusTooManyRequests, "Slow down."},
	} {
		denial := c.denial
		answer, err := Allows(u, auth.Ability[member](func(context.Context, *member) error { return denial }))
		if err != nil || answer.Allowed || answer.Status != c.status || (c.message != "" && answer.Message != c.message) {
			t.Errorf("%s: %+v", name, answer)
		}
	}
	if answer, _ := Record(editArticle)(ctxpanel.NewPanelPageRecordContext(requestAs(&User[member]{Model: &member{ID: 1}}), httptest.NewRecorder(), nil)); answer.Status != http.StatusNotFound {
		t.Errorf("a page without its record: %+v", answer)
	}
}
