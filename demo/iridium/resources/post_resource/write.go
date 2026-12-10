package post_resource

import (
	"context"

	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/field/fields"
	"github.com/goiridium/iridium/core/field/layout/repeater"
	"github.com/goiridium/iridium/core/form"
	"github.com/goiridium/iridium/core/page/pages"
	"go.laravel.com/db"
	"go.laravel.com/model"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/laravelrules"

	"app/handlers/posts"
	"app/models"
	"app/policies"
)

// Drafts are several posts written at once on the Write page.
type Drafts struct {
	Posts []Draft
}

// Draft is one row of Drafts.
type Draft struct {
	Title string
	Body  string
}

// Write writes several posts at once, each checked by posts.StorePost's
// rules: a message lands on the row it is about.
func Write() *pages.PanelFormPage[Drafts] {
	// No driver: Action writes the posts.
	f := form.New[Drafts](nil).
		ID("drafts").
		FillModel(func(*ctxform.FormSubmit[Drafts]) (*Drafts, error) {
			return &Drafts{Posts: make([]Draft, 2)}, nil
		}).
		Schema(
			repeater.NewRepeater[Drafts]("Posts").Schema(
				fields.NewInput[Drafts]("Title").Required().MaxLength(255),
				fields.NewTextArea[Drafts]("Body").Required(),
			),
		).
		Validate(laravelrules.ValidateWith[Drafts, posts.StorePosts]()).
		Action(func(ctx *ctxform.FormSubmit[Drafts]) error {
			drafts, err := ctx.FormModel()
			if err != nil {
				return err
			}
			err = db.Transaction(ctx.GetRequest().Context(), func(ctx context.Context) error {
				for _, d := range drafts.Posts {
					if err := model.Create(ctx, &models.Post{Title: d.Title, Body: d.Body}); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			ctx.HardRedirect("/post")
			return nil
		})
	return pages.NewPanelFormPage[Drafts]("Write", "write", f).
		Title("Write posts").
		CanAccess(iridiumlaravel.Page(policies.CreatePost()))
}
