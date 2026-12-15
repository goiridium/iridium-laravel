package post_resource

import (
	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/enum"
	"github.com/goiridium/iridium/core/page/pages"

	"go.laravel.com/auth"

	iridiumlaravel "github.com/goiridium/iridium-laravel"

	"app/models"
	"app/policies"
)

// Create adds a record.
func Create(d driver.IDriver[models.Post]) *pages.PanelFormPage[models.Post] {
	f := RecordForm(d).Action(func(ctx *ctxform.FormSubmit[models.Post]) error {
		_, err := ctx.Save()
		return err
	})
	return pages.NewPanelFormPage[models.Post]("Create", "create", f).
		Authorize(iridiumlaravel.Page(policies.CreatePost())).
		TitleFn(func(ctx *ctxpanel.PanelPage) (string, error) {
			// Laravel's signed-in user, read inside an Iridium callback.
			if id := auth.ID(ctx.GetRequest().Context()); id != "" {
				return "Create Post (Laravel user " + id + ")", nil
			}
			return "Create Post (no Laravel user)", nil
		}).
		Operation(enum.FormOperationCreate.String())
}
