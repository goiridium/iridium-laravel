package laraveldriver_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/goiridium/iridium/core/driver"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/goiridium/iridium-laravel/laraveldriver"
)

type Author struct {
	model.Model

	ID   uint
	Name string
}

type Post struct {
	model.Model

	ID        uint
	Title     string
	Slug      string
	AuthorID  uint
	Author    *Author   `model:"belongs_to"`
	Comments  []Comment `model:"has_many"`
	Summary   *Summary  `model:"has_one"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Comment struct {
	model.Model

	ID       uint
	PostID   uint
	Body     string
	AuthorID uint
	Author   *Author `model:"belongs_to"`
}

type Summary struct {
	model.Model

	ID     uint
	PostID uint
	Text   string
}

var errLocked = errors.New("the post is locked")

// Creating, Updating and Deleting are Laravel model hooks: the driver's
// writes run them.
func (p *Post) Creating(context.Context) error {
	if p.Slug == "" {
		p.Slug = slug(p.Title)
	}
	return nil
}

func (p *Post) Updating(_ context.Context, values db.Values) error {
	if title, ok := values["title"].(string); ok {
		values["slug"] = slug(title)
	}
	return nil
}

func (p *Post) Deleting(context.Context) error {
	if p.Title == "locked" {
		return errLocked
	}
	return nil
}

func slug(title string) string {
	return strings.ReplaceAll(strings.ToLower(title), " ", "-")
}

// blog opens a database with the blog's tables.
func blog(t *testing.T) *db.DB {
	t.Helper()
	conn := openSQLite(t)
	createTable(t, conn, "authors", func(b *db.Blueprint) {
		b.ID()
		b.String("name")
	})
	createTable(t, conn, "posts", func(b *db.Blueprint) {
		b.ID()
		b.String("title")
		b.String("slug")
		b.Integer("author_id").Default(0)
		b.Timestamp("created_at").Nullable()
		b.Timestamp("updated_at").Nullable()
	})
	createTable(t, conn, "comments", func(b *db.Blueprint) {
		b.ID()
		b.Integer("post_id")
		b.String("body")
		b.Integer("author_id").Default(0)
	})
	createTable(t, conn, "summaries", func(b *db.Blueprint) {
		b.ID()
		b.Integer("post_id")
		b.String("text")
	})
	return conn
}

// seed creates two authors and a post by the first, with two comments (one
// by each author) and a summary.
func seed(t *testing.T, conn *db.DB) (ada, bob Author, post Post) {
	t.Helper()
	ctx := conn.Context(context.Background())
	ada, bob = Author{Name: "Ada"}, Author{Name: "Bob"}
	post = Post{Title: "First post"}
	must(t, model.Create(ctx, &ada))
	must(t, model.Create(ctx, &bob))
	post.AuthorID = ada.ID
	must(t, model.Create(ctx, &post))
	must(t, model.CreateRelated(ctx, &post, &Comment{Body: "nice", AuthorID: bob.ID}, "comments"))
	must(t, model.CreateRelated(ctx, &post, &Comment{Body: "thanks", AuthorID: ada.ID}, "comments"))
	must(t, model.CreateRelated(ctx, &post, &Summary{Text: "about the first post"}, "summary"))
	return ada, bob, post
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// commentsOf returns the bodies of a post's comments as stored, in ID order.
func commentsOf(t *testing.T, conn *db.DB, postID uint) []string {
	t.Helper()
	comments, err := model.Query[Comment]().WhereEq("post_id", postID).OrderBy("id").Get(conn.Context(context.Background()))
	must(t, err)
	bodies := make([]string, len(comments))
	for i, c := range comments {
		bodies[i] = c.Body
	}
	return bodies
}

func TestLoadsRelationships(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	_, _, seeded := seed(t, conn)
	posts := laraveldriver.New[Post]().On(conn)
	ctx := context.Background()

	// Iridium names relationships by their Go names, and forms also name
	// fields that aren't relationships and repeater rows.
	post, err := posts.FindByID(ctx, fmt.Sprint(seeded.ID), "Author", "Comments.Author", "Summary", "Title", "Comments[0]")
	must(t, err)
	if post.Author == nil || post.Author.Name != "Ada" {
		t.Errorf("Author: %+v", post.Author)
	}
	if len(post.Comments) != 2 || post.Comments[0].Author == nil || post.Comments[0].Author.Name != "Bob" {
		t.Errorf("Comments.Author: %+v", post.Comments)
	}
	if post.Summary == nil || post.Summary.Text != "about the first post" {
		t.Errorf("Summary: %+v", post.Summary)
	}

	page, err := posts.Query(ctx, driver.Query{
		Fields: []driver.Field{{Name: "Title"}, {Name: "Author.Name"}, {Name: "Comments.Author.Name"}, {Name: "Summary.Text", Relationship: "Summary"}},
		Limit:  10,
	})
	must(t, err)
	if len(page.Models) != 1 {
		t.Fatalf("Query: %d posts", len(page.Models))
	}
	got := page.Models[0]
	if got.Author == nil || got.Summary == nil || len(got.Comments) != 2 || got.Comments[1].Author == nil {
		t.Errorf("Query didn't load the columns' relationships: %+v", got)
	}

	found, err := posts.FindByIDs(ctx, []string{fmt.Sprint(seeded.ID)}, "Author")
	must(t, err)
	if len(found) != 1 || found[0].Author == nil {
		t.Errorf("FindByIDs: %+v", found)
	}

	// model.Model tells a missing author from one the read didn't ask for.
	orphan := Post{Title: "No author"}
	must(t, model.Create(conn.Context(ctx), &orphan))
	asked, err := posts.FindByID(ctx, fmt.Sprint(orphan.ID), "Author")
	must(t, err)
	if asked.Author != nil || !asked.RelationLoaded("author") {
		t.Errorf("a missing author that was asked for: %+v, loaded %t", asked.Author, asked.RelationLoaded("author"))
	}
	unasked, err := posts.FindByID(ctx, fmt.Sprint(orphan.ID))
	must(t, err)
	if unasked.RelationLoaded("author") {
		t.Error("an author the read didn't ask for is marked as loaded")
	}
}

func TestSavesHasMany(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	ada, bob, seeded := seed(t, conn)
	posts := laraveldriver.New[Post]().On(conn).Saves[Comment]("Comments")
	ctx := context.Background()

	// Create creates the rows a new record holds.
	created, err := posts.Create(ctx, &Post{Title: "Second", AuthorID: bob.ID, Comments: []Comment{{Body: "one"}, {Body: "two"}}})
	must(t, err)
	if got := commentsOf(t, conn, created[0].ID); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("comments created with the post: %q", got)
	}

	// An edit form names the relationships its fields edit.
	post, err := posts.FindByID(ctx, fmt.Sprint(seeded.ID), "Comments")
	must(t, err)
	post.Comments[0].Body = "very nice" // edited
	// A form builds its model from what its fields hold, so a row may come
	// without the key that puts it under the record.
	post.Comments[0].PostID = 0
	post.Comments = append(post.Comments[:1], Comment{Body: "new one", AuthorID: ada.ID}) // one removed, one added
	updated, err := posts.Update(driver.WithRelations(ctx, "Comments"), post)
	must(t, err)
	if got := commentsOf(t, conn, seeded.ID); !slices.Equal(got, []string{"very nice", "new one"}) {
		t.Errorf("comments after the edit: %q", got)
	}
	if len(updated[0].Comments) != 2 {
		t.Errorf("Update returned %d comments, want the 2 stored", len(updated[0].Comments))
	}
	if got := commentsOf(t, conn, created[0].ID); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("another post's comments changed: %q", got)
	}

	// A row of another record can't be moved here by its ID.
	other, err := posts.FindByID(ctx, fmt.Sprint(created[0].ID), "Comments")
	must(t, err)
	post, err = posts.FindByID(ctx, fmt.Sprint(seeded.ID), "Comments")
	must(t, err)
	post.Title = "Retitled"
	post.Comments = append(post.Comments, other.Comments[0])
	if _, err := posts.Update(driver.WithRelations(ctx, "Comments"), post); !errors.Is(err, driver.ErrNotFound) {
		t.Errorf("an edit holding another post's comment: %v, want driver.ErrNotFound", err)
	}
	stored, err := posts.FindByID(ctx, fmt.Sprint(seeded.ID))
	must(t, err)
	if stored.Title != "First post" || !slices.Equal(commentsOf(t, conn, created[0].ID), []string{"one", "two"}) {
		t.Errorf("the refused edit was written: %q, %q", stored.Title, commentsOf(t, conn, created[0].ID))
	}

	// An update that doesn't name the relationship leaves it alone.
	post.Comments = nil
	_, err = posts.Update(ctx, post)
	must(t, err)
	if got := commentsOf(t, conn, seeded.ID); len(got) != 2 {
		t.Errorf("an update that names no relationship changed the comments: %q", got)
	}
}

// plainPost is a post whose struct doesn't embed model.Model.
type plainPost struct {
	ID       uint
	Title    string
	Slug     string
	Comments []Comment `model:"has_many,foreign_key=post_id"`
}

func (plainPost) TableName() string { return "posts" }

// A form whose FillModel reads the record itself names the relationships its
// fields show, whether or not the record was read with them.
func TestSavesKeepsRowsTheRecordWasReadWithout(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	_, _, seeded := seed(t, conn)
	posts := laraveldriver.New[Post]().On(conn).Saves[Comment]("Comments")
	ctx := driver.WithRelations(context.Background(), "Comments")

	post, err := posts.FindByID(ctx, fmt.Sprint(seeded.ID))
	must(t, err)
	post.Title = "Renamed"
	updated, err := posts.Update(ctx, post)
	must(t, err)
	if got := commentsOf(t, conn, seeded.ID); len(got) != 2 {
		t.Fatalf("saving a post read without its 2 comments left %q", got)
	}
	if updated[0].Title != "Renamed" || len(updated[0].Comments) != 2 {
		t.Errorf("Update returned %+v, want the new title and the 2 comments", updated[0])
	}

	// That post was read with its comments, so nil is a list the user emptied.
	updated[0].Comments = nil
	_, err = posts.Update(ctx, updated[0])
	must(t, err)
	if got := commentsOf(t, conn, seeded.ID); len(got) != 0 {
		t.Errorf("an emptied list left %q", got)
	}
}

// Without model.Model a record can't tell an emptied list from one it was
// read without, so nil is an emptied one.
func TestSavesEmptiesAListWithoutModelState(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	_, _, seeded := seed(t, conn)
	posts := laraveldriver.New[plainPost]().On(conn).Saves[Comment]("Comments")
	ctx := driver.WithRelations(context.Background(), "Comments")

	post, err := posts.FindByID(ctx, fmt.Sprint(seeded.ID), "Comments")
	must(t, err)
	if len(post.Comments) != 2 {
		t.Fatalf("read %d comments, want 2", len(post.Comments))
	}
	post.Comments = nil
	_, err = posts.Update(ctx, post)
	must(t, err)
	if got := commentsOf(t, conn, seeded.ID); len(got) != 0 {
		t.Errorf("an emptied list left %q", got)
	}
}

func TestSavesHasOne(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	_, _, seeded := seed(t, conn)
	posts := laraveldriver.New[Post]().On(conn).Saves[Summary]("summary")
	ctx := driver.WithRelations(context.Background(), "Summary")

	post, err := posts.FindByID(ctx, fmt.Sprint(seeded.ID), "Summary")
	must(t, err)
	summaryID := post.Summary.ID
	post.Summary.Text = "edited"
	updated, err := posts.Update(ctx, post)
	must(t, err)
	if updated[0].Summary == nil || updated[0].Summary.ID != summaryID || updated[0].Summary.Text != "edited" {
		t.Errorf("the summary wasn't edited in place: %+v", updated[0].Summary)
	}

	// A form has no way to remove a has_one: nil leaves it alone.
	post.Summary = nil
	updated, err = posts.Update(ctx, post)
	must(t, err)
	if updated[0].Summary == nil || updated[0].Summary.Text != "edited" {
		t.Errorf("a nil has_one changed the summary: %+v", updated[0].Summary)
	}

	// A new row replaces the stored one.
	post.Summary = &Summary{Text: "replaced"}
	updated, err = posts.Update(ctx, post)
	must(t, err)
	if updated[0].Summary == nil || updated[0].Summary.ID == summaryID || updated[0].Summary.Text != "replaced" {
		t.Errorf("the summary wasn't replaced: %+v", updated[0].Summary)
	}
	count, err := model.Query[Summary]().Count(conn.Context(context.Background()))
	must(t, err)
	if count != 1 {
		t.Errorf("%d summaries stored, want the replacement only", count)
	}
}

func TestSavesBelongsTo(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	ada, bob, seeded := seed(t, conn)
	posts := laraveldriver.New[Post]().On(conn).Saves[Author]("Author")
	ctx := driver.WithRelations(context.Background(), "Author")

	post, err := posts.FindByID(ctx, fmt.Sprint(seeded.ID), "Author")
	must(t, err)
	post.Author.Name = "Ada Lovelace"
	_, err = posts.Update(ctx, post)
	must(t, err)
	stored, err := model.Find[Author](conn.Context(context.Background()), ada.ID)
	must(t, err)
	if stored.Name != "Ada Lovelace" {
		t.Errorf("the author's edit wasn't saved: %q", stored.Name)
	}

	// A changed key (a select) wins over the related row still loaded.
	post, err = posts.FindByID(ctx, fmt.Sprint(seeded.ID), "Author")
	must(t, err)
	post.AuthorID = bob.ID
	post.Author.Name = "overwritten"
	updated, err := posts.Update(ctx, post)
	must(t, err)
	if updated[0].Author == nil || updated[0].Author.Name != "Bob" {
		t.Errorf("the post doesn't point at the author picked: %+v", updated[0].Author)
	}
	stored, err = model.Find[Author](conn.Context(context.Background()), ada.ID)
	must(t, err)
	if stored.Name != "Ada Lovelace" {
		t.Errorf("the author the post left was edited: %q", stored.Name)
	}
}

func TestUnsavedRelationshipIsLeftAlone(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	_, _, seeded := seed(t, conn)
	posts := laraveldriver.New[Post]().On(conn)
	ctx := driver.WithRelations(context.Background(), "Comments")

	post, err := posts.FindByID(ctx, fmt.Sprint(seeded.ID), "Comments")
	must(t, err)
	post.Comments = nil
	post.Title = "Edited"
	updated, err := posts.Update(ctx, post)
	must(t, err)
	if updated[0].Title != "Edited" || len(commentsOf(t, conn, seeded.ID)) != 2 {
		t.Errorf("without Saves, the comments changed or the post wasn't: %+v", updated[0])
	}
}

func TestSavesPanicsOnMistakes(t *testing.T) {
	t.Parallel()
	for name, register := range map[string]func(){
		"no such relationship":     func() { laraveldriver.New[Post]().Saves[Comment]("Replies") },
		"another model":            func() { laraveldriver.New[Post]().Saves[Summary]("Comments") },
		"not a relationship field": func() { laraveldriver.New[Post]().Saves[Author]("Title") },
		"a type with a join row":   func() { laraveldriver.New[Article]().Saves[PlacedTag]("Placed") },
		"a scope of a has_many": func() {
			laraveldriver.New[Post]().Saves[Comment]("Comments", func(_ context.Context, q *model.Builder[Comment]) *model.Builder[Comment] { return q })
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("Saves didn't panic")
				}
			}()
			register()
		})
	}
}

func TestHooksAndEvents(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	posts := laraveldriver.New[Post]().On(conn)
	ctx := context.Background()

	created, err := posts.Create(ctx, &Post{Title: "Hello World"}, &Post{Title: "locked"})
	must(t, err)
	if created[0].Slug != "hello-world" {
		t.Errorf("Creating didn't run: slug %q", created[0].Slug)
	}
	if created[0].CreatedAt.IsZero() || created[0].UpdatedAt.IsZero() {
		t.Errorf("Laravel didn't stamp the timestamps: %+v", created[0])
	}

	created[0].Title = "Goodbye World"
	updated, err := posts.Update(ctx, created[0])
	must(t, err)
	if updated[0].Slug != "goodbye-world" {
		t.Errorf("Updating didn't run, or didn't see the title change: slug %q", updated[0].Slug)
	}

	// Deleting runs for each row: it refuses the locked post, and the
	// transaction keeps the other.
	if err := posts.Delete(ctx, created...); !errors.Is(err, errLocked) {
		t.Errorf("Delete of a locked post: %v, want the hook's error", err)
	}
	if page, err := posts.Query(ctx, driver.Query{Limit: 10}); err != nil || page.Total != 2 {
		t.Fatalf("after the refused delete: %v, %v", page, err)
	}
	// WithFastDelete deletes with one statement, without the hooks.
	must(t, laraveldriver.New[Post]().On(conn).WithFastDelete().Delete(ctx, created...))
	if page, err := posts.Query(ctx, driver.Query{Limit: 10}); err != nil || page.Total != 0 {
		t.Fatalf("after the fast delete: %v, %v", page, err)
	}
}

func TestRefusedNamesAreErrors(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	seed(t, conn)
	posts := laraveldriver.New[Post]().On(conn)
	for name, query := range map[string]driver.Query{
		"filter through a relationship": {Filters: []driver.Filter{{Name: "Author.Name", Values: []string{"Ada"}}}},
		"search through a relationship": {Search: driver.Search{Value: "Ada", Fields: []string{"Title", "Author.Name"}}},
		"sort through a relationship":   {Sorts: []driver.Sort{{Field: "Author.Name", Direction: driver.Ascending}}},
		"unknown filter":                {Filters: []driver.Filter{{Name: "Nope", Values: []string{"x"}}}},
		"unknown search field":          {Search: driver.Search{Value: "x", Fields: []string{"Nope"}}},
		"unknown sort":                  {Sorts: []driver.Sort{{Field: "Nope", Direction: driver.Descending}}},
	} {
		t.Run(name, func(t *testing.T) {
			query.Limit = 10
			if _, err := posts.Query(context.Background(), query); err == nil {
				t.Error("not refused")
			}
		})
	}
	if err := posts.CheckFilter("Author.Name"); err == nil {
		t.Error("CheckFilter accepted a filter through a relationship")
	}
	if err := posts.CheckFilter("AuthorID"); err != nil {
		t.Errorf("CheckFilter refused a column: %v", err)
	}
	if err := posts.CheckFilter("CreatedAt"); err == nil {
		t.Error("CheckFilter accepted a time field")
	}
}

func TestCustomQueries(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	ada, bob, _ := seed(t, conn)
	ctx := conn.Context(context.Background())
	must(t, model.Create(ctx, &Post{Title: "Bob's notes", AuthorID: bob.ID}))
	must(t, model.Create(ctx, &Post{Title: "Quiet", AuthorID: ada.ID}))
	type B = model.Builder[Post]
	posts := laraveldriver.New[Post]().On(conn).
		WithFilter("author", func(q *B, f driver.Filter) *B { return q.WhereRelationEq("author", "name", f.Get()) }).
		WithSearch("Author.Name", func(q *B, s driver.Search) *B {
			return q.HasWhere[Author]("author", func(a *model.Builder[Author]) *model.Builder[Author] {
				return a.WhereLike("name", "%"+s.Value+"%", false)
			})
		}).
		WithSort("Comments", func(q *B, s driver.Sort) *B {
			if s.Direction.Desc() {
				return q.OrderByCountDesc("comments")
			}
			return q.OrderByCount("comments")
		})

	titles := func(q driver.Query) []string {
		t.Helper()
		q.Limit = 10
		page, err := posts.Query(context.Background(), q)
		must(t, err)
		var out []string
		for _, p := range page.Models {
			out = append(out, p.Title)
		}
		return out
	}
	if got := titles(driver.Query{Filters: []driver.Filter{{Name: "author", Values: []string{"Ada"}}}}); !slices.Equal(got, []string{"First post", "Quiet"}) {
		t.Errorf("custom filter: %q", got)
	}
	// An exact filter, as a field's Unique asks with, compares the field itself:
	// a custom filter may match only part of the text.
	loose := laraveldriver.New[Post]().On(conn).WithFilter("Title", func(q *B, f driver.Filter) *B { return q.WhereLike("title", "%"+f.Get()+"%", false) })
	for exact, want := range map[bool]int{false: 1, true: 0} {
		page, err := loose.Query(context.Background(), driver.Query{Filters: []driver.Filter{{Name: "Title", Values: []string{"First"}, Exact: exact}}, Limit: 10})
		must(t, err)
		if len(page.Models) != want {
			t.Errorf("a filter with Exact %t found %d posts titled First, want %d", exact, len(page.Models), want)
		}
	}
	// A custom search of one field ORs with the default search of another.
	if got := titles(driver.Query{Search: driver.Search{Value: "first", Fields: []string{"Title", "Author.Name"}}}); !slices.Equal(got, []string{"First post"}) {
		t.Errorf("search on the title: %q", got)
	}
	if got := titles(driver.Query{Search: driver.Search{Value: "bo", Fields: []string{"Title", "Author.Name"}}}); !slices.Equal(got, []string{"Bob's notes"}) {
		t.Errorf("search on the author: %q", got)
	}
	if got := titles(driver.Query{Sorts: []driver.Sort{{Field: "Comments", Direction: driver.Descending}}}); got[0] != "First post" {
		t.Errorf("custom sort: %q", got)
	}
}

func TestContexts(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	errRollback := errors.New("roll back")

	// A context with no database is an error, not a panic.
	if _, err := laraveldriver.New[Post]().Query(context.Background(), driver.Query{Limit: 1}); err == nil {
		t.Error("Query on a context with no database didn't fail")
	}

	// Without On, the driver runs on the context's database, as on a
	// request; with On, on its own. Either way it joins a transaction the
	// context carries.
	for name, posts := range map[string]*laraveldriver.Driver[Post]{
		"the context's database": laraveldriver.New[Post](),
		"On":                     laraveldriver.New[Post]().On(conn),
	} {
		err := db.Transaction(conn.Context(context.Background()), func(ctx context.Context) error {
			if _, err := posts.Create(ctx, &Post{Title: "rolled back"}); err != nil {
				return err
			}
			if page, err := posts.Query(ctx, driver.Query{Limit: 1}); err != nil || page.Total != 1 {
				return fmt.Errorf("the post isn't seen inside the transaction: %v, %v", page, err)
			}
			return errRollback
		})
		if !errors.Is(err, errRollback) {
			t.Fatalf("%s: %v", name, err)
		}
		count, err := model.Query[Post]().Count(conn.Context(context.Background()))
		must(t, err)
		if count != 0 {
			t.Errorf("%s: the driver's write outlived the transaction it ran in", name)
		}
	}

	// WithQueryContext scopes by the context, so one driver serves every user.
	type authorKey struct{}
	ctx := conn.Context(context.Background())
	ada, bob := Author{Name: "Ada"}, Author{Name: "Bob"}
	must(t, model.Create(ctx, &ada))
	must(t, model.Create(ctx, &bob))
	must(t, model.Create(ctx, &Post{Title: "by Ada", AuthorID: ada.ID}))
	must(t, model.Create(ctx, &Post{Title: "by Bob", AuthorID: bob.ID}))
	mine := laraveldriver.New[Post]().On(conn).WithQueryContext(func(ctx context.Context, q *model.Builder[Post]) *model.Builder[Post] {
		return q.WhereEq("author_id", ctx.Value(authorKey{}))
	})
	page, err := mine.Query(context.WithValue(context.Background(), authorKey{}, bob.ID), driver.Query{Limit: 10})
	must(t, err)
	if len(page.Models) != 1 || page.Models[0].Title != "by Bob" {
		t.Errorf("WithQueryContext: %+v", page.Models)
	}
}

func TestLaravelPanicBecomesAnError(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	// A scope naming a column the model doesn't have makes Laravel panic.
	posts := laraveldriver.New[Post]().On(conn).WithQuery(func(q *model.Builder[Post]) *model.Builder[Post] {
		return q.WhereEq("no_such_column", 1)
	})
	if _, err := posts.Query(context.Background(), driver.Query{Limit: 1}); err == nil || !strings.Contains(err.Error(), "no_such_column") {
		t.Errorf("Query with a broken scope: %v, want an error naming the column", err)
	}
}

func TestUpsertWithAnID(t *testing.T) {
	t.Parallel()
	conn := blog(t)
	posts := laraveldriver.New[Post]().On(conn)
	ctx := context.Background()
	upserted, err := posts.Upsert(ctx, &Post{ID: 500, Title: "imported"})
	must(t, err)
	if upserted[0].ID != 500 || upserted[0].Slug != "imported" {
		t.Errorf("Upsert with a new ID: %+v", upserted[0])
	}
	created, err := posts.Create(ctx, &Post{Title: "next"})
	must(t, err)
	if created[0].ID <= 500 {
		t.Errorf("a record created after one upserted with ID 500 got ID %d", created[0].ID)
	}
}
