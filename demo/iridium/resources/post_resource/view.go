package post_resource

import (
	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/enum"
	"github.com/goiridium/iridium/core/form"
	"github.com/goiridium/iridium/core/page/pages"

	iridiumlaravel "github.com/goiridium/iridium-laravel"

	"app/models"
	"app/policies"
)

// View shows one record.
func View(d driver.IDriver[models.Post]) *pages.PanelFormRecordPage[models.Post] {
	return pages.NewPanelFormRecordPage[models.Post]("View", "{id}/view", Details(d)).
		Title("Post").
		Authorize(iridiumlaravel.Record(policies.ViewPost)).
		Operation(enum.FormOperationView.String()).
		TabHidden()
}

// Details is what the view page shows. Add a display field for each value to
// show, for example DisplayText("Name") or DisplayBadge("Status"). Display
// fields show values and are never saved.
func Details(d driver.IDriver[models.Post]) *form.FormDefinitionResolvable[models.Post] {
	return Form(d).
		Schema(
			DisplayText("Title"),
			DisplayText("Body"),
			DisplayText("Published"),
		)
}
