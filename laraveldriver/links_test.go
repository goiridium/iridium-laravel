package laraveldriver_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/goiridium/iridium/core/driver"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/goiridium/iridium-laravel/laraveldriver"
)

// Article is linked to tags and topics, each through a join table.
type Article struct {
	model.Model

	ID    uint
	Title string
	Tags  []Tag `model:"belongs_to_many"`
	// Placed are the tags with their join rows, and Pinned the tags whose
	// join row is pinned.
	Placed []PlacedTag `model:"belongs_to_many"`
	Pinned []Tag       `model:"belongs_to_many,scope=WherePinned"`
	Topics []Topic     `model:"morph_to_many,name=topicable"`
}

type Tag struct {
	model.Model

	ID   uint
	Name string
	Team string
}

// WherePinned is a scope that reads the join row.
func (Tag) WherePinned(q *model.Builder[Tag]) *model.Builder[Tag] {
	return q.WhereRaw("article_tag.pinned = ?", true)
}

type PlacedTag struct {
	Tag
	Join struct {
		Pinned    bool
		CreatedAt *time.Time
	} `model:"join"`
}

type Topic struct {
	model.Model

	ID       uint
	Name     string
	Articles []Article `model:"morphed_by_many,name=topicable" form:"-"`
}

// library opens a database with the articles' tables, and creates four tags
// (news, go, and the hidden and secret of the staff) and two topics.
func library(t *testing.T, conn *db.DB) (tags []Tag, topics []Topic) {
	t.Helper()
	createTable(t, conn, "articles", func(b *db.Blueprint) {
		b.ID()
		b.String("title")
	})
	createTable(t, conn, "tags", func(b *db.Blueprint) {
		b.ID()
		b.String("name")
		b.String("team").Default("")
	})
	createTable(t, conn, "article_tag", func(b *db.Blueprint) {
		b.ID()
		b.ForeignID("article_id").Constrained()
		b.ForeignID("tag_id").Constrained()
		b.Boolean("pinned").Default(false)
		b.Timestamp("created_at").Nullable()
	})
	createTable(t, conn, "topics", func(b *db.Blueprint) {
		b.ID()
		b.String("name")
	})
	// Without foreign keys, as a polymorphic join table can't have them all.
	createTable(t, conn, "topicables", func(b *db.Blueprint) {
		b.Integer("topic_id")
		b.Integer("topicable_id")
		b.String("topicable_type")
	})
	ctx := conn.Context(context.Background())
	tags = []Tag{{Name: "news"}, {Name: "go"}, {Name: "hidden", Team: "staff"}, {Name: "secret", Team: "staff"}}
	must(t, model.CreateMany(ctx, tags))
	topics = []Topic{{Name: "science"}, {Name: "travel"}}
	must(t, model.CreateMany(ctx, topics))
	return tags, topics
}

// linkRow is a join row between an article and a tag, as stored.
type linkRow struct {
	ID     int64
	TagID  uint
	Pinned bool
}

// linksOf returns an article's join rows as stored, in the order they were
// added.
func linksOf(t *testing.T, conn *db.DB, article uint) []linkRow {
	t.Helper()
	rows, err := db.Table("article_tag").Where("article_id", "=", article).OrderBy("id").Get[linkRow](conn.Context(context.Background()))
	must(t, err)
	return rows
}

// linkedTags returns the IDs of the tags an article is linked to, in the
// order they were linked.
func linkedTags(t *testing.T, conn *db.DB, article uint) []uint {
	t.Helper()
	var ids []uint
	for _, row := range linksOf(t, conn, article) {
		ids = append(ids, row.TagID)
	}
	return ids
}

func namesOf(tags []Tag) []string {
	var names []string
	for _, tag := range tags {
		names = append(names, tag.Name)
	}
	slices.Sort(names)
	return names
}

func TestSavesManyToMany(t *testing.T) {
	t.Parallel()
	eachDatabase(t, func(t *testing.T, conn *db.DB) {
		tags, _ := library(t, conn)
		news, golang, hidden := tags[0].ID, tags[1].ID, tags[2].ID
		articles := laraveldriver.New[Article]().On(conn).Saves[Tag]("Tags")
		ctx := driver.WithRelations(context.Background(), "Tags")
		read := func(id uint) *Article {
			t.Helper()
			article, err := articles.FindByID(ctx, fmt.Sprint(id), "Tags")
			must(t, err)
			return article
		}

		// A form gives the tags it links by their IDs alone.
		created, err := articles.Create(ctx, &Article{Title: "First", Tags: []Tag{{ID: news}, {ID: golang}, {ID: news}}}, &Article{Title: "Second", Tags: []Tag{{ID: news}}})
		must(t, err)
		first, second := created[0].ID, created[1].ID
		if got := linkedTags(t, conn, first); !slices.Equal(got, []uint{news, golang}) {
			t.Fatalf("created with tags %v, want %v", got, []uint{news, golang})
		}
		if got := namesOf(created[0].Tags); !slices.Equal(got, []string{"go", "news"}) {
			t.Errorf("Create returned the tags %q, want them as stored", got)
		}

		// An edit of something else leaves the join rows as they are.
		must(t, model.UpdateJoinRow(conn.Context(ctx), created[0], golang, db.Values{"pinned": true}, "tags"))
		before := linksOf(t, conn, first)
		article := read(first)
		article.Title = "Renamed"
		updated, err := articles.Update(ctx, article)
		must(t, err)
		if got := linksOf(t, conn, first); !slices.Equal(got, before) {
			t.Errorf("an edit of the title changed the join rows from %+v to %+v", before, got)
		}
		if updated[0].Title != "Renamed" || len(updated[0].Tags) != 2 {
			t.Errorf("Update returned %+v", updated[0])
		}

		// One tag linked, one unlinked. The one that stays keeps its row, and
		// the linked tag its name.
		article = read(first)
		article.Tags = []Tag{{ID: hidden}, {ID: golang}}
		updated, err = articles.Update(ctx, article)
		must(t, err)
		after := linksOf(t, conn, first)
		if len(after) != 2 || after[0] != before[1] || after[1].TagID != hidden || after[1].Pinned {
			t.Errorf("the join rows went from %+v to %+v, want the pinned one kept and one for tag %d", before, after, hidden)
		}
		if got := namesOf(updated[0].Tags); !slices.Equal(got, []string{"go", "hidden"}) {
			t.Errorf("Update returned the tags %q", got)
		}
		if got := linkedTags(t, conn, second); !slices.Equal(got, []uint{news}) {
			t.Errorf("another article's tags changed to %v", got)
		}

		// A refused link saves nothing, on an edit or on a new record.
		for name, refused := range map[string]Tag{"without an ID": {Name: "new"}, "that doesn't exist": {ID: 999}} {
			article = read(first)
			article.Title, article.Tags = "Refused", []Tag{{ID: golang}, refused}
			_, err := articles.Update(ctx, article)
			if err == nil || refused.ID != 0 && !errors.Is(err, driver.ErrNotFound) {
				t.Errorf("an edit linking a tag %s: %v", name, err)
			}
			_, err = articles.Create(ctx, &Article{Title: "Refused", Tags: []Tag{refused}})
			if err == nil || refused.ID != 0 && !errors.Is(err, driver.ErrNotFound) {
				t.Errorf("a new article linking a tag %s: %v", name, err)
			}
		}
		if got := linksOf(t, conn, first); !slices.Equal(got, after) || read(first).Title != "Renamed" {
			t.Errorf("a refused edit was saved: %+v, %q", got, read(first).Title)
		}
		if count, err := model.Query[Article]().Count(conn.Context(ctx)); err != nil || count != 2 {
			t.Errorf("%d articles stored, %v, want the 2 that weren't refused", count, err)
		}

		// Only a save that names the tags, of an article read with them, can
		// leave it none.
		unread, err := articles.FindByID(ctx, fmt.Sprint(first))
		must(t, err)
		_, err = articles.Update(ctx, unread)
		must(t, err)
		article = read(first)
		article.Tags = nil
		_, err = articles.Update(context.Background(), article)
		must(t, err)
		if got := linksOf(t, conn, first); !slices.Equal(got, after) {
			t.Errorf("a save that didn't show the tags changed the join rows to %+v", got)
		}
		article = read(first)
		article.Tags = nil
		updated, err = articles.Update(ctx, article)
		must(t, err)
		if got := linkedTags(t, conn, first); len(got) != 0 || len(updated[0].Tags) != 0 {
			t.Errorf("an emptied list left the tags %v", got)
		}
		if names, err := model.Query[Tag]().OrderBy("id").Pluck[string](conn.Context(ctx), "name"); err != nil || !slices.Equal(names, []string{"news", "go", "hidden", "secret"}) {
			t.Errorf("the tags themselves are now %q, %v", names, err)
		}
	})
}

// topicLink is a row of the polymorphic join table.
type topicLink struct {
	TopicID       uint
	TopicableID   uint
	TopicableType string
}

func TestSavesPolymorphicManyToMany(t *testing.T) {
	t.Parallel()
	eachDatabase(t, func(t *testing.T, conn *db.DB) {
		_, topics := library(t, conn)
		science, travel := topics[0].ID, topics[1].ID
		articles := laraveldriver.New[Article]().On(conn).Saves[Topic]("Topics")
		background := conn.Context(context.Background())
		stored := func() []topicLink {
			t.Helper()
			rows, err := db.Table("topicables").OrderBy("topicable_type").OrderBy("topic_id").OrderBy("topicable_id").Get[topicLink](background)
			must(t, err)
			return rows
		}

		created, err := articles.Create(background, &Article{Title: "First", Topics: []Topic{{ID: science}}})
		must(t, err)
		first := created[0].ID
		// A video with the article's ID shares the table.
		video := topicLink{TopicID: science, TopicableID: first, TopicableType: "video"}
		must(t, db.Table("topicables").Insert(background, db.Values{"topic_id": video.TopicID, "topicable_id": video.TopicableID, "topicable_type": video.TopicableType}))

		ctx := driver.WithRelations(context.Background(), "Topics")
		article, err := articles.FindByID(ctx, fmt.Sprint(first), "Topics")
		must(t, err)
		article.Topics = []Topic{{ID: travel}}
		_, err = articles.Update(ctx, article)
		must(t, err)
		if want := []topicLink{{travel, first, "article"}, video}; !slices.Equal(stored(), want) {
			t.Errorf("after the article's edit the links are %v, want %v", stored(), want)
		}

		// The table has no foreign keys to refuse a topic that doesn't exist.
		article.Topics = []Topic{{ID: travel}, {ID: 999}}
		if _, err := articles.Update(ctx, article); !errors.Is(err, driver.ErrNotFound) || len(stored()) != 2 {
			t.Errorf("linking a topic that doesn't exist: %v, leaving %v", err, stored())
		}

		// The other way round: a topic's articles.
		second, err := articles.Create(background, &Article{Title: "Second"})
		must(t, err)
		byTopic := laraveldriver.New[Topic]().On(conn).Saves[Article]("Articles")
		ctx = driver.WithRelations(context.Background(), "Articles")
		topic, err := byTopic.FindByID(ctx, fmt.Sprint(travel), "Articles")
		must(t, err)
		if len(topic.Articles) != 1 || topic.Articles[0].ID != first {
			t.Fatalf("the topic's articles: %+v", topic.Articles)
		}
		topic.Articles = []Article{{ID: second[0].ID}}
		_, err = byTopic.Update(ctx, topic)
		must(t, err)
		if want := []topicLink{{travel, second[0].ID, "article"}, video}; !slices.Equal(stored(), want) {
			t.Errorf("after the topic's edit the links are %v, want %v", stored(), want)
		}
	})
}

// A list whose type holds the join row shows the join table's columns.
func TestSavesManyToManyWithItsJoinRows(t *testing.T) {
	t.Parallel()
	eachDatabase(t, func(t *testing.T, conn *db.DB) {
		tags, _ := library(t, conn)
		news, golang := tags[0].ID, tags[1].ID
		articles := laraveldriver.New[Article]().On(conn).Saves[Tag]("Placed")
		background := conn.Context(context.Background())
		article := Article{Title: "First"}
		must(t, model.Create(background, &article))
		must(t, model.AttachWith(background, &article, map[uint]db.Values{news: {"pinned": true}}, "tags"))

		ctx := driver.WithRelations(context.Background(), "Placed")
		read, err := articles.FindByID(ctx, fmt.Sprint(article.ID), "Placed")
		must(t, err)
		read.Placed = append(read.Placed, PlacedTag{Tag: Tag{ID: golang}})
		updated, err := articles.Update(ctx, read)
		must(t, err)
		got := updated[0].Placed
		slices.SortFunc(got, func(a, b PlacedTag) int { return int(a.ID) - int(b.ID) })
		if len(got) != 2 || got[0].Name != "news" || !got[0].Join.Pinned || got[0].Join.CreatedAt != nil {
			t.Fatalf("the tags are %+v, want the first one's join row as it was", got)
		}
		if got[1].Name != "go" || got[1].Join.Pinned || got[1].Join.CreatedAt == nil {
			t.Errorf("the linked tag is %+v, want the table's defaults and the time it was linked", got[1])
		}
	})
}

type teamKey struct{}

// visibleTags are the tags anyone sees, and those of the user's team.
func visibleTags(ctx context.Context, q *model.Builder[Tag]) *model.Builder[Tag] {
	team, _ := ctx.Value(teamKey{}).(string)
	return q.WhereEq("team", "").OrWhere("team", "=", team)
}

func TestSavesManyToManyTheUserSees(t *testing.T) {
	t.Parallel()
	eachDatabase(t, func(t *testing.T, conn *db.DB) {
		tags, _ := library(t, conn)
		news, golang, hidden, secret := tags[0].ID, tags[1].ID, tags[2].ID, tags[3].ID
		articles := laraveldriver.New[Article]().On(conn).Saves[Tag]("Tags", visibleTags)
		guest := driver.WithRelations(context.Background(), "Tags")
		staff := context.WithValue(guest, teamKey{}, "staff")
		created, err := articles.Create(staff, &Article{Title: "First", Tags: []Tag{{ID: news}, {ID: hidden}}})
		must(t, err)
		id := created[0].ID
		save := func(ctx context.Context, change func(*Article)) error {
			t.Helper()
			article, err := articles.FindByID(ctx, fmt.Sprint(id), "Tags")
			must(t, err)
			change(article)
			_, err = articles.Update(ctx, article)
			return err
		}
		links := func(what string, want ...uint) {
			t.Helper()
			if got := linkedTags(t, conn, id); !slices.Equal(got, want) {
				t.Fatalf("%s: the tags are %v, want %v", what, got, want)
			}
		}

		// Every read, an edit's result included, holds the tags its user sees.
		for who, want := range map[context.Context][]string{guest: {"news"}, staff: {"hidden", "news"}} {
			one, err := articles.FindByID(who, fmt.Sprint(id), "Tags")
			must(t, err)
			several, err := articles.FindByIDs(who, []string{fmt.Sprint(id)}, "Tags")
			must(t, err)
			page, err := articles.Query(who, driver.Query{Limit: 10, Fields: []driver.Field{{Name: "Tags.Name"}}})
			must(t, err)
			edited, err := articles.Update(who, &Article{ID: id, Title: "First"})
			must(t, err)
			for read, article := range map[string]*Article{"FindByID": one, "FindByIDs": several[0], "Query": &page.Models[0], "Update": edited[0]} {
				if got := namesOf(article.Tags); !slices.Equal(got, want) {
					t.Errorf("%s as %v read the tags %q, want %q", read, who.Value(teamKey{}), got, want)
				}
			}
		}

		must(t, save(guest, func(a *Article) { a.Tags = []Tag{{ID: golang}} }))
		links("a guest swapped news for go", hidden, golang)
		must(t, save(guest, func(a *Article) { a.Tags = append(a.Tags, Tag{ID: hidden}) }))
		links("a guest's article held the hidden tag too", hidden, golang)
		must(t, save(guest, func(a *Article) { a.Tags = nil }))
		links("a guest removed every tag", hidden)

		if err := save(guest, func(a *Article) { a.Tags = append(a.Tags, Tag{ID: secret}) }); !errors.Is(err, driver.ErrNotFound) {
			t.Errorf("a guest linked a tag they can't see: %v", err)
		}
		links("the link was refused", hidden)
		if _, err := articles.Create(guest, &Article{Title: "Second", Tags: []Tag{{ID: secret}}}); !errors.Is(err, driver.ErrNotFound) {
			t.Errorf("a guest created an article with a tag they can't see: %v", err)
		}

		must(t, save(staff, func(a *Article) { a.Tags = []Tag{{ID: secret}} }))
		links("the staff swapped hidden for secret", secret)
	})
}

// A relationship with a scope of its own links only what it then reads.
func TestSavesManyToManyWithinItsScope(t *testing.T) {
	t.Parallel()
	eachDatabase(t, func(t *testing.T, conn *db.DB) {
		tags, _ := library(t, conn)
		news, golang := tags[0].ID, tags[1].ID
		articles := laraveldriver.New[Article]().On(conn).Saves[Tag]("Pinned")
		background := conn.Context(context.Background())
		article := Article{Title: "First"}
		must(t, model.Create(background, &article))
		must(t, model.AttachWith(background, &article, map[uint]db.Values{news: {"pinned": true}, golang: {"pinned": false}}, "tags"))
		before := linksOf(t, conn, article.ID)

		ctx := driver.WithRelations(context.Background(), "Pinned")
		read, err := articles.FindByID(ctx, fmt.Sprint(article.ID), "Pinned")
		must(t, err)
		if got := namesOf(read.Pinned); !slices.Equal(got, []string{"news"}) {
			t.Fatalf("the pinned tags are %q", got)
		}
		// go is linked already, but isn't pinned: a second row would hide there.
		read.Pinned = append(read.Pinned, Tag{ID: golang})
		if _, err := articles.Update(ctx, read); !errors.Is(err, driver.ErrNotFound) {
			t.Errorf("linking a tag the relationship leaves out: %v, want driver.ErrNotFound", err)
		}
		if got := linksOf(t, conn, article.ID); !slices.Equal(got, before) {
			t.Errorf("the refused edit changed the join rows to %+v", got)
		}
		read.Pinned = nil
		_, err = articles.Update(ctx, read)
		must(t, err)
		if got := linkedTags(t, conn, article.ID); !slices.Equal(got, []uint{golang}) {
			t.Errorf("after unlinking the pinned tags, the article has %v, want the one that isn't pinned", got)
		}
	})
}
