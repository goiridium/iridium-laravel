package post_resource

import (
	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/enum"
	"github.com/goiridium/iridium/core/page"
	"github.com/goiridium/iridium/core/page/pages"

	iridiumlaravel "github.com/goiridium/iridium-laravel"

	"app/models"
	"app/policies"
)

// Edit changes a record.
func Edit(d driver.IDriver[models.Post]) *pages.PanelFormRecordPage[models.Post] {
	f := RecordForm(d).Action(func(ctx *ctxform.FormSubmit[models.Post]) error {
		_, err := ctx.Save()
		return err
	})
	return pages.NewPanelFormRecordPage[models.Post]("Edit", "{id}/edit", f).
		Title("Edit Post").
		Authorize(iridiumlaravel.Record(policies.UpdatePost)).
		Operation(enum.FormOperationEdit.String()).
		TabHidden()
}

// EditButton is the view page's Edit button: it opens the same record's edit
// page, for the users policies.UpdatePost allows.
func EditButton(edit *pages.PanelFormRecordPage[models.Post]) *page.HeaderRecordAction[models.Post] {
	return page.NewHeaderRecordAction[models.Post]("Edit").
		Authorize(iridiumlaravel.Record(policies.UpdatePost)).
		Callback(func(ctx *ctxpanel.PanelPageRecord[models.Post]) error {
			url, err := edit.URL(ctx.Request) // {id} comes from the view page's route
			if err != nil {
				return err
			}
			ctx.Redirect(url)
			return nil
		})
}
