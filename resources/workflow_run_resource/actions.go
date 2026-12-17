package workflow_run_resource

import (
	"net/http"
	"strings"

	"github.com/a-h/templ"
	"go.laravel.com/workflow"

	"github.com/goiridium/iridium-icons/icon/icons"
	iauth "github.com/goiridium/iridium/bootstrap/auth"
	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/context/ctxtable"
	"github.com/goiridium/iridium/core/notification"
	"github.com/goiridium/iridium/core/page"
	"github.com/goiridium/iridium/core/table/tableactions"
)

const (
	cancelTitle       = "Cancel this run?"
	cancelDescription = "The step it is running finishes, and no other starts. A cancelled run can't be retried."
	cancelSubmit      = "Cancel the run"
)

// besideHandle keeps a row's button clear of the handle that resizes an
// infinitely scrolling table, in its corner.
var besideHandle = templ.Attributes{"style": "margin-right: 1.75rem"}

func retryRow(s settings) *tableactions.RowAction[WorkflowRun] {
	return RowAction("Retry").Icon(icons.RotateCcw).Outline().Small().Attributes(besideHandle).
		Authorize(func(ctx *ctxtable.TableRowAction[WorkflowRun]) (iauth.Response, error) {
			return s.may(ctx, ctx.Model.unretryable())
		}).
		Callback(func(ctx *ctxtable.TableRowAction[WorkflowRun]) error {
			ctx.RefreshTable()
			return retry(ctx, ctx.Model)
		})
}

func cancelRow(s settings) *tableactions.RowAction[WorkflowRun] {
	return RowAction("Cancel").Icon(icons.Ban).Outline().Small().Attributes(besideHandle).
		Authorize(func(ctx *ctxtable.TableRowAction[WorkflowRun]) (iauth.Response, error) {
			return s.may(ctx, ctx.Model.uncancellable())
		}).
		ModalTitle(cancelTitle).ModalDescription(cancelDescription).ModalSubmitLabel(cancelSubmit).
		ModalForm(cancelForm())
}

func retryRecord(s settings) *page.HeaderRecordAction[WorkflowRun] {
	return RecordAction("Retry").Icon(icons.RotateCcw).
		Authorize(func(ctx *ctxpanel.PanelPageRecord[WorkflowRun]) (iauth.Response, error) {
			return s.may(ctx, ctx.Model.unretryable())
		}).
		Callback(func(ctx *ctxpanel.PanelPageRecord[WorkflowRun]) error {
			ctx.Reload()
			return retry(ctx, ctx.Model)
		})
}

func cancelRecord(s settings) *page.HeaderRecordAction[WorkflowRun] {
	return RecordAction("Cancel").Icon(icons.Ban).Destructive().
		Authorize(func(ctx *ctxpanel.PanelPageRecord[WorkflowRun]) (iauth.Response, error) {
			return s.may(ctx, ctx.Model.uncancellable())
		}).
		ModalTitle(cancelTitle).ModalDescription(cancelDescription).ModalSubmitLabel(cancelSubmit).
		ModalForm(cancelForm().ReloadModalParentAfterSubmit())
}

// may is whether the user may act on a run: the ability of New decides first,
// then why, the reason the run can't be acted on, or "". Refusing it here
// hides the button, as HiddenFn would, and also tells whoever clicks one that
// is out of date why nothing happened.
func (s settings) may(ctx ctxbase.CustomContext, why string) (iauth.Response, error) {
	answer, err := s.manage(ctx)
	if err != nil || !answer.Allowed || why == "" {
		return answer, err
	}
	return iauth.DenyWithStatus(http.StatusConflict, why), nil
}

// retry queues a failed run again, from the step that failed.
func retry(ctx ctxbase.CustomContext, run *WorkflowRun) error {
	retried, err := workflow.Retry(ctx.GetRequest().Context(), workflow.RunID(run.ID))
	if err != nil {
		return err
	}
	if !retried { // it changed since the button's check
		notification.New("The run wasn't retried").Danger().Description(hasntFailed).Send(ctx)
		return nil
	}
	notification.New("Run retried").Success().Send(ctx)
	return nil
}

// cancelForm cancels a run for a reason, if the user gives one. Laravel keeps
// the reason as the run's Error.
func cancelForm() *WorkflowRunForm {
	return Form(Driver()).
		Schema(FormTextArea("Error").Label("Reason").Description("Optional. The run's page shows it.")).
		DisableSuccessNotification().
		Action(func(ctx *ctxform.FormSubmit[WorkflowRun]) error {
			run, err := ctx.FormModel()
			if err != nil {
				return err
			}
			cancelled, err := workflow.Cancel(ctx.GetRequest().Context(), workflow.RunID(run.ID), strings.TrimSpace(run.Error))
			if err != nil {
				return err
			}
			if !cancelled { // it changed since the button's check
				return ctx.Halt(hasEnded)
			}
			notification.New("Run cancelled").Success().Send(ctx)
			return nil
		})
}
