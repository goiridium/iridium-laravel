package post_resource

import (
	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/page"

	iridiumlaravel "github.com/goiridium/iridium-laravel"

	"app/models"
	"app/policies"
)

// DeleteButton is the view page's Delete button, for the users
// policies.DeletePost allows: it asks for the user's password, then deletes
// the post and goes back to the list.
func DeleteButton(d driver.IDriver[models.Post]) *page.HeaderRecordAction[models.Post] {
	return page.NewHeaderRecordAction[models.Post]("Delete", d).
		Authorize(iridiumlaravel.Record(policies.DeletePost)).
		Destructive().
		ModalTitle("Delete this post?").
		ModalDescription("Type your password to delete it.").
		ModalSubmitLabel("Delete").
		ModalForm(Form(d).
			Schema(iridiumlaravel.ConfirmPassword[models.Post]()).
			Action(func(ctx *ctxform.FormSubmit[models.Post]) error {
				post, err := ctx.FormModel()
				if err != nil {
					return err
				}
				if err := ctx.Driver.Delete(ctx.GetRequest().Context(), post); err != nil {
					return err
				}
				ctx.HardRedirect("/post")
				return nil
			}))
}
