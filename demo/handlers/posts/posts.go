package posts

import (
	"go.laravel.com/auth"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
	"app/policies"
)

// StorePost is what a post is written with. The admin panel's post form
// checks it too (laravelrules.ValidateWith), so both share these rules.
type StorePost struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	Published bool   `json:"published"`

	editing *models.Post
}

func (f *StorePost) Rules() validation.Rules {
	unique := model.Unique[models.Post]()
	if f.editing != nil {
		unique = unique.Ignore(f.editing)
	}
	// The labels match the admin panel's, and keep a row's messages
	// ("posts.1.title") readable.
	return validation.For(f,
		rule.Field(&f.Title, rule.Required, rule.Max(255), unique).Label("title"),
		rule.Field(&f.Body, rule.Required).Label("body"),
	)
}

// Editing has the title's Unique rule ignore post, the one being edited.
func (f *StorePost) Editing(post *models.Post) { f.editing = post }

// StorePosts writes several posts at once; each is checked as StorePost.
type StorePosts struct {
	Posts []StorePost `json:"posts"`
}

func (f *StorePosts) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Posts, rule.Required))
}

func Store(r *web.Request) *web.Response {
	if err := auth.Authorize(r, policies.CreatePost()); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[StorePost]()
	if err != nil {
		return web.Fail(err)
	}
	post := models.Post{Title: form.Title, Body: form.Body, Published: form.Published}
	if err := model.Create(r, &post); err != nil {
		return web.Fail(err)
	}
	return web.Created(post)
}
