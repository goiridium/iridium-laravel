package failed_job_resource

import (
	"fmt"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/queue"

	"github.com/goiridium/iridium-icons/icon/icons"
	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/context/ctxtable"
	"github.com/goiridium/iridium/core/notification"
	"github.com/goiridium/iridium/core/page"
	"github.com/goiridium/iridium/core/page/pages"
	"github.com/goiridium/iridium/core/table/tableactions"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/internal/gate"
)

const unrecoverable = "A deleted job can't be retried."

func retryRow(s settings) *tableactions.RowAction[FailedJob] {
	return RowAction("Retry").Icon(icons.RotateCcw).Outline().Small().
		Authorize(gate.For[*ctxtable.TableRowAction[FailedJob]](s.manage)).
		Callback(func(ctx *ctxtable.TableRowAction[FailedJob]) error {
			retryJobs(ctx, []FailedJob{*ctx.Model})
			ctx.RefreshTable()
			refreshOthers(ctx)
			return nil
		})
}

func deleteRow(s settings) *tableactions.RowAction[FailedJob] {
	return RowAction("Delete").Icon(icons.Trash2).Ghost().Small().
		Authorize(gate.For[*ctxtable.TableRowAction[FailedJob]](s.manage)).
		RequiresConfirmation().
		ConfirmationTitle("Delete this failed job?").
		ConfirmationMessage(unrecoverable).
		Callback(func(ctx *ctxtable.TableRowAction[FailedJob]) error {
			ctx.RefreshTable()
			return deleteJobs(ctx, ctx.Model)
		})
}

func retrySelected(s settings) *tableactions.BulkAction[FailedJob] {
	return BulkAction("Retry").Icon(icons.RotateCcw).
		Authorize(gate.For[*ctxtable.TableBulkAction[FailedJob]](s.manage)).
		Callback(func(ctx *ctxtable.TableBulkAction[FailedJob]) error {
			retryJobs(ctx, ctx.Models)
			ctx.RefreshTable()
			refreshOthers(ctx)
			return nil
		})
}

func deleteSelected(s settings) *tableactions.BulkAction[FailedJob] {
	return BulkAction("Delete").Icon(icons.Trash2).Destructive().
		Authorize(gate.For[*ctxtable.TableBulkAction[FailedJob]](s.manage)).
		RequiresConfirmation().
		ConfirmationTitle("Delete the selected failed jobs?").
		ConfirmationMessage(unrecoverable).
		Callback(func(ctx *ctxtable.TableBulkAction[FailedJob]) error {
			jobs := make([]*FailedJob, len(ctx.Models))
			for i := range ctx.Models {
				jobs[i] = &ctx.Models[i]
			}
			ctx.RefreshTable()
			return deleteJobs(ctx, jobs...)
		})
}

// deleteAll deletes every failed job, as queue:flush does, whatever the
// table's search shows.
func deleteAll(s settings) *tableactions.HeaderAction[FailedJob] {
	return HeaderAction("Delete all").Icon(icons.Trash2).Outline().
		Authorize(gate.For[*ctxtable.Table[FailedJob]](s.manage)).
		RequiresConfirmation().
		ConfirmationTitle("Delete every failed job?").
		ConfirmationMessage("This includes the ones your search leaves out. " + unrecoverable).
		Callback(func(ctx *ctxtable.Table[FailedJob]) error {
			c := ctx.GetRequest().Context()
			var deleted int64
			if store := queue.From(c).Failed(); store != nil {
				var err error
				if deleted, err = store.Flush(c, time.Time{}); err != nil {
					return err
				}
			}
			ctx.RefreshTable()
			tellDeleted(ctx, deleted)
			return nil
		})
}

func retryRecord(s settings, list *pages.PanelTablePage[FailedJob]) *page.HeaderRecordAction[FailedJob] {
	return RecordAction("Retry").Icon(icons.RotateCcw).
		Authorize(gate.For[*ctxpanel.PanelPageRecord[FailedJob]](s.manage)).
		Callback(func(ctx *ctxpanel.PanelPageRecord[FailedJob]) error {
			if retryJobs(ctx, []FailedJob{*ctx.Model}) == 0 {
				return nil
			}
			refreshOthers(ctx)
			return backTo(list, ctx)
		})
}

func deleteRecord(s settings, list *pages.PanelTablePage[FailedJob]) *page.HeaderRecordAction[FailedJob] {
	return RecordAction("Delete").Icon(icons.Trash2).Destructive().
		Authorize(gate.For[*ctxpanel.PanelPageRecord[FailedJob]](s.manage)).
		RequiresConfirmation().
		ConfirmationTitle("Delete this failed job?").
		ConfirmationMessage(unrecoverable).
		Callback(func(ctx *ctxpanel.PanelPageRecord[FailedJob]) error {
			if err := deleteJobs(ctx, ctx.Model); err != nil {
				return err
			}
			return backTo(list, ctx)
		})
}

func deleteJobs(ctx ctxbase.CustomContext, jobs ...*FailedJob) error {
	if err := Driver().Delete(ctx.GetRequest().Context(), jobs...); err != nil {
		return err
	}
	tellDeleted(ctx, int64(len(jobs)))
	return nil
}

// tellDeleted says that n jobs were deleted, and refreshes the table wherever
// else it is open.
func tellDeleted(ctx ctxbase.CustomContext, n int64) {
	title := fmt.Sprintf("%d jobs deleted", n)
	if n == 1 {
		title = "Job deleted"
	}
	notification.New(title).Success().Send(ctx)
	refreshOthers(ctx)
}

// backTo opens the table, since the page's job is gone.
func backTo(list *pages.PanelTablePage[FailedJob], ctx *ctxpanel.PanelPageRecord[FailedJob]) error {
	url, err := list.URL(ctx.Request)
	if err != nil {
		return err
	}
	ctx.Redirect(url)
	return nil
}

// refreshOthers refreshes the table wherever else it is open.
func refreshOthers(ctx ctxbase.CustomContext) {
	c := ctx.GetRequest().Context()
	if err := iridiumlaravel.Refresh(c, tableID); err != nil {
		laravel.Report(c, err)
	}
}
