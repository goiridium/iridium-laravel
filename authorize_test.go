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

	if !Allows(page(&User[member]{Model: ada}), editArticle(own)).Allowed {
		t.Error("the author was refused")
	}
	if Allows(page(&User[member]{Model: bob}), editArticle(own)).Allowed {
		t.Error("another user was allowed")
	}
	if !Allows(page(&User[member]{Model: &member{ID: 3, Admin: true}}), editArticle(own)).Allowed {
		t.Error("an admin was refused")
	}
	// A user type whose pointer is Iridium's user reaches the ability as itself.
	var got *staffer
	staff := &staffer{ID: 4}
	if !Allows(page(staff), auth.Ability[staffer](func(_ context.Context, s *staffer) error { got = s; return nil })).Allowed || got != staff {
		t.Errorf("the ability got %v, want the panels' user %v", got, staff)
	}
	if logged.Len() != 0 {
		t.Errorf("denials were logged:\n%s", logged)
	}
}

func TestAllowsRefusesGuestsUnlessTheAbilityTakesThem(t *testing.T) {
	ran := false
	members := auth.Ability[member](func(context.Context, *member) error { ran = true; return nil })
	if Allows(guestContext{}, members).Allowed || ran {
		t.Errorf("a guest was allowed, or the ability ran (%v)", ran)
	}
	var seen *member = &member{}
	anyone := auth.GuestAbility[member](func(_ context.Context, m *member) error { seen = m; return nil })
	if !Allows(guestContext{}, anyone).Allowed || seen != nil {
		t.Errorf("a guest ability refused a guest, or got %v", seen)
	}
}

func TestAllowsRefusesWhatFailsAndLogsIt(t *testing.T) {
	cases := map[string]struct {
		user    user.IUser
		ability auth.Ability[member]
		log     string
	}{
		"an error": {
			user:    &User[member]{Model: &member{ID: 1}},
			ability: func(context.Context, *member) error { return errors.New("database is down") },
			log:     "database is down",
		},
		"a panic": {
			user:    &User[member]{Model: &member{ID: 1}},
			ability: func(context.Context, *member) error { panic("nil map") },
			log:     "nil map",
		},
		"a user of another type": {
			user:    &staffer{ID: 1},
			ability: func(context.Context, *member) error { return nil },
			log:     "takes a *iridiumlaravel.member",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			logged := logs(t)
			if Allows(page(c.user), c.ability).Allowed {
				t.Fatal("allowed")
			}
			if !strings.Contains(logged.String(), c.log) {
				t.Errorf("the log doesn't say %q:\n%s", c.log, logged)
			}
		})
	}
	// A policy's function that panics making the ability is refused too.
	logged := logs(t)
	broken := func(*article) auth.Ability[member] { panic("policy bug") }
	ctx := &ctxtable.TableRowAction[article]{Context: ctxbase.NewContext(requestAs(&User[member]{Model: &member{ID: 1}}), httptest.NewRecorder()), Model: &article{}}
	if Row(broken)(ctx).Allowed || !strings.Contains(logged.String(), "policy bug") {
		t.Errorf("a panicking policy was allowed, or not logged:\n%s", logged)
	}
}

func TestPageAndForAreCallbacks(t *testing.T) {
	admins := auth.Ability[member](func(_ context.Context, m *member) error { return auth.Allow(m.Admin) })
	if !Page(admins)(page(&User[member]{Model: &member{Admin: true}})).Allowed || Page(admins)(page(&User[member]{Model: &member{}})).Allowed {
		t.Error("Page doesn't follow the ability")
	}
	table := &ctxtable.Table[article]{}
	table.Context = ctxbase.NewContext(requestAs(&User[member]{Model: &member{Admin: true}}), httptest.NewRecorder())
	if !For[*ctxtable.Table[article]](admins)(table).Allowed {
		t.Error("For refused an admin")
	}
}

func TestRecordRowAndBulkPassTheRecords(t *testing.T) {
	bob := &User[member]{Model: &member{ID: 2}}
	own, other := article{ID: 1, AuthorID: 2}, article{ID: 2, AuthorID: 1}

	record := func(a *article) *ctxpanel.PanelPageRecord[article] {
		return ctxpanel.NewPanelPageRecordContext(requestAs(bob), httptest.NewRecorder(), a)
	}
	if !Record(editArticle)(record(&own)).Allowed || Record(editArticle)(record(&other)).Allowed {
		t.Error("Record doesn't follow the page's record")
	}
	if Record(editArticle)(record(nil)).Allowed {
		t.Error("Record allowed a page without its record")
	}

	row := func(a *article) *ctxtable.TableRowAction[article] {
		return &ctxtable.TableRowAction[article]{Context: ctxbase.NewContext(requestAs(bob), httptest.NewRecorder()), Model: a}
	}
	if !Row(editArticle)(row(&own)).Allowed || Row(editArticle)(row(&other)).Allowed {
		t.Error("Row doesn't follow the row's record")
	}

	bulk := func(models ...article) *ctxtable.TableBulkAction[article] {
		return &ctxtable.TableBulkAction[article]{Context: ctxbase.NewContext(requestAs(bob), httptest.NewRecorder()), Models: models}
	}
	if !Bulk(editArticle)(bulk(own, own)).Allowed {
		t.Error("Bulk refused records the ability allows")
	}
	if Bulk(editArticle)(bulk(own, other)).Allowed {
		t.Error("Bulk allowed a selection with a refused record")
	}
	if Bulk(editArticle)(bulk()).Allowed {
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
		answer := Allows(u, auth.Ability[member](func(context.Context, *member) error { return denial }))
		if answer.Allowed || answer.Status != c.status || (c.message != "" && answer.Message != c.message) {
			t.Errorf("%s: %+v", name, answer)
		}
	}
	if answer := Record(editArticle)(ctxpanel.NewPanelPageRecordContext(requestAs(&User[member]{Model: &member{ID: 1}}), httptest.NewRecorder(), nil)); answer.Status != http.StatusNotFound {
		t.Errorf("a page without its record: %+v", answer)
	}
}
