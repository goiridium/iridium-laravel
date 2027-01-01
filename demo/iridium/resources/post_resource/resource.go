//go:generate go run github.com/goiridium/iridium/cmd/alias -type=Post -source=models/post.go
package post_resource

import (
	"context"
	"fmt"

	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/context/ctxtable"
	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/enum"
	"github.com/goiridium/iridium/core/form"
	"github.com/goiridium/iridium/core/notification"
	"github.com/goiridium/iridium/core/page/pages"
	"github.com/goiridium/iridium/core/resource"
	"github.com/goiridium/iridium/core/table"
	"github.com/goiridium/iridium/core/table/tableactions"
	"go.laravel.com/db"
	"go.laravel.com/model"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/laravelfiles"
	"github.com/goiridium/iridium-laravel/laravelrules"

	"app/handlers/posts"
	"app/jobs"
	"app/models"
	"app/policies"
)

// New is the admin section for models.Post: a table of the records and pages
// to view, create and edit one. Pass the driver that stores them, for example
// laraveldriver.New[models.Post](), and add the resource to a panel with
// PanelItems. The policies package decides who sees and does what.
//
// go generate writes typed helpers for models.Post into this package
// (TextColumn("Name"), FormInput("Name"), ...); run iridium prune:aliases once
// the code compiles. The helpers take names such as Form, Table and
// PostResource, so don't declare those here.
func New(d driver.IDriver[models.Post]) *resource.BaseResource[models.Post] {
	view, edit := View(d), Edit(d)
	view.HeaderActions(EditButton(edit), DeleteButton(d))
	return resource.New[models.Post]("Post").
		Authorize(iridiumlaravel.Page(policies.ViewAnyPost())).
		Pages(List(d, view), view, Create(d), edit, Write())
}

// List is the resource's first page: the table of records. Clicking a row
// opens that record's view page.
func List(d driver.IDriver[models.Post], view *pages.PanelFormRecordPage[models.Post]) *pages.PanelTablePage[models.Post] {
	return pages.NewPanelTablePage[models.Post]("List", "", ListTable(d).ClickRecordPage(view)).
		Title("Post")
}

// ListTable lists the records. Add a column for each field to show, for
// example TextColumn("Name").
func ListTable(d driver.IDriver[models.Post]) *table.TableDefinition[models.Post] {
	return Table(d).ID("posts").Live().
		Columns(
			ImageColumn("Image").StateFn(laravelfiles.ColumnURL[models.Post](images, models.ImagesDir)),
			TextColumn("Title").Searchable().Sortable(),
			TextColumn("Published"),
			TextColumn("CreatedAt").Label("Created").DateTime().Sortable(),
		).
		RowActions(DeleteRow()).
		BulkActions(PublishSelected(), DeleteSelected())
}

// PublishSelected publishes the selected drafts on the queue, as one batch,
// if policies.UpdatePost allows every selected post. When the batch is done,
// the user finds it in their inbox. The table refreshes as each post is
// saved (listeners.All).
func PublishSelected() *tableactions.BulkAction[models.Post] {
	return BulkAction("Publish").
		Authorize(iridiumlaravel.Bulk(policies.UpdatePost)).
		Callback(func(ctx *ctxtable.TableBulkAction[models.Post]) error {
			var publish []any
			for _, post := range ctx.Models {
				if !post.Published {
					publish = append(publish, jobs.PublishPost{PostID: post.ID})
				}
			}
			if len(publish) == 0 {
				notification.New("Those posts are published already").Info().Send(ctx)
				return nil
			}
			me, _ := ctx.User()
			_, err := iridiumlaravel.DispatchBatch(ctx.GetRequest().Context(), "Publish posts", publish, iridiumlaravel.Done{
				UserID: me.GetID(),
				Title:  "Published " + postsCount(len(publish)),
			})
			if err != nil {
				return err
			}
			notification.New("Publishing " + postsCount(len(publish))).Info().Send(ctx)
			return nil
		})
}

func postsCount(n int) string {
	if n == 1 {
		return "1 post"
	}
	return fmt.Sprintf("%d posts", n)
}

// DeleteRow deletes a post, for the users policies.DeletePost allows: the
// rows it refuses have no Delete button.
func DeleteRow() *tableactions.RowAction[models.Post] {
	return RowAction("Delete").
		Authorize(iridiumlaravel.Row(policies.DeletePost)).
		RequiresConfirmation().
		Callback(func(ctx *ctxtable.TableRowAction[models.Post]) error {
			if err := model.Delete(ctx.GetRequest().Context(), ctx.Model); err != nil {
				return err
			}
			ctx.RefreshTable()
			return nil
		})
}

// DeleteSelected deletes the selected posts, if policies.DeletePost allows
// every one: a selection with another author's post is refused.
func DeleteSelected() *tableactions.BulkAction[models.Post] {
	return BulkAction("Delete").
		Authorize(iridiumlaravel.Bulk(policies.DeletePost)).
		RequiresConfirmation().
		Callback(func(ctx *ctxtable.TableBulkAction[models.Post]) error {
			err := db.Transaction(ctx.GetRequest().Context(), func(tx context.Context) error {
				for i := range ctx.Models {
					if err := model.Delete(tx, &ctx.Models[i]); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			ctx.RefreshTable()
			return nil
		})
}

// editing has StorePost's Unique rule ignore the post an edit form saves.
func editing(ctx *ctxform.FormSubmit[models.Post], f *posts.StorePost) error {
	if ctx.Operation != enum.FormOperationEdit.String() {
		return nil
	}
	post, err := ctx.Record()
	if err != nil {
		return err
	}
	f.Editing(post)
	return nil
}

// storePost checks the post forms with posts.StorePost, the rules the
// app's own handler validates with.
var storePost = laravelrules.For[models.Post, posts.StorePost](laravelrules.Prepare(editing))

// RecordForm is used by the create and edit pages. Add a field for each
// model field to edit, for example FormInput("Name"). Its builders give the
// browser hints; posts.StorePost's rules decide, through storePost's Rule on
// each field it checks.
func RecordForm(d driver.IDriver[models.Post]) *form.FormDefinitionResolvable[models.Post] {
	return Form(d).ID("post").WarnOnRecordChange().
		BeforeAction(storePost.Rest).
		Schema(
			FormInput("Title").Required().MaxLength(255).Rules(storePost.Rule()),
			FormTextArea("Body").Required().Rules(storePost.Rule()),
			FormSwitch("Published"),
			FormFileUpload("Image", images).Path(models.ImagesDir).
				Accept([]string{"image/*"}).
				AllowedExtensions([]string{"png", "jpg", "jpeg", "gif", "webp"}).
				MaxSizeBytes(5<<20),
		)
}

// images stores posts' images on their Laravel disk (models.ImagesDisk).
var images = laravelfiles.Disk(models.ImagesDisk())
