//go:generate go run github.com/goiridium/iridium/cmd/alias -type=FailedJob -source=resources/failed_job_resource/failed_job.go

// Package failed_job_resource is an admin page of the jobs Laravel's queue
// gave up on, with what queue:failed, queue:retry, queue:forget and
// queue:flush do: it shows each failed job and its error, and retries and
// deletes them.
//
//	panel.PanelItems(failed_job_resource.New(policies.ManageQueues()).NavGroup("System"))
//
// New, ShowPayload and Live are what an app uses. The package's other helpers
// (Table, Form, TextColumn, ...) are Iridium's generated ones, for the
// package itself.
package failed_job_resource

import (
	"context"

	"github.com/a-h/templ"
	"go.laravel.com/queue"

	"github.com/goiridium/iridium-icons/icon/icons"
	"github.com/goiridium/iridium/core/context/ctxdriver"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/enum"
	"github.com/goiridium/iridium/core/resource"

	"github.com/goiridium/iridium-laravel/internal/gate"
)

// Option changes what the pages of New show.
type Option func(*settings)

type settings struct {
	manage  gate.Check
	payload gate.Check // nil shows payloads to nobody
}

// New is the section of the queue's failed jobs: a table of them, and a page
// for each with its whole error. Add it to a panel with PanelItems.
//
// The ability names who may see the pages, and retry and delete the jobs.
// Every page, row action and bulk action checks it, as iridiumlaravel.Allows
// does: anyone else is refused, and has no sidebar entry. New panics without
// one.
//
// Job payloads are left out, since they can hold personal data: see
// ShowPayload. Errors are always shown, and can hold some too.
func New[U any, A ~func(context.Context, *U) error](ability A, options ...Option) *resource.BaseResource[FailedJob] {
	s := settings{manage: gate.Ability("failed_job_resource.New", ability)}
	for _, option := range options {
		option(&s)
	}
	view := ViewPage(details(s)).
		TitleFn(func(ctx *ctxpanel.PanelPageRecord[FailedJob]) (string, error) { return ctx.Model.Job, nil }).
		Description("A job the queue gave up on.")
	list := ListPage(listTable(s).ClickRecordPage(view)).
		Title("Failed jobs").
		Description("Jobs the queue gave up on.").
		ContentSize(enum.PageSizeFull).
		NavHidden() // the resource's own entry opens it
	view.HeaderActions(retryRecord(s, list), deleteRecord(s, list))

	return Resource("Failed jobs").
		NavIcon(icons.CircleAlert).
		Authorize(gate.For[*ctxpanel.PanelPage](s.manage)).
		Pages(list, view)
}

// ShowPayload shows a failed job's data, the fields it was dispatched with,
// on its page to the users an ability allows, besides New's:
//
//	failed_job_resource.New(policies.ManageQueues(), failed_job_resource.ShowPayload(policies.ReadPayloads()))
//
// Without it nobody sees them.
func ShowPayload[U any, A ~func(context.Context, *U) error](ability A) Option {
	show := gate.Ability("failed_job_resource.ShowPayload", ability)
	return func(s *settings) { s.payload = show }
}

// tableID is the table's FEID, which Live refreshes.
const tableID = "failed-jobs"

func listTable(s settings) *FailedJobTable {
	return Table(Driver()).ID(tableID).Live().
		Columns(
			TextColumn("Job").Searchable().Sortable(),
			TextColumn("Error").Searchable().Limit(100).ComponentAttributes(wrapped).
				StateFn(func(_ string, ctx TableCellContext) (string, error) { return ctx.Model.headline(), nil }),
			TextColumn("Queue").Searchable().Sortable(),
			TextColumn("FailedAt").Label("Failed").DateTime(seconds).Sortable(),
		).
		DefaultSort("FailedAt", driver.Descending).
		PerPage(25, 50, 100).
		EmptyMessageFn(func(ctx *ctxdriver.Table) (string, error) {
			if queue.From(ctx.GetRequest().Context()).Failed() == nil {
				return "This app doesn't keep its failed jobs.", nil
			}
			return "No failed jobs.", nil
		}).
		HeaderActions(deleteAll(s)).
		RowActions(retryRow(s), deleteRow(s)).
		BulkActions(retrySelected(s), deleteSelected(s))
}

func details(s settings) *FailedJobForm {
	return Form(Driver()).Schema(
		FormCard("Failure").SchemaColumns(map[string]int{"xs": 1, "md": 3}).Schema(
			DisplayText("Queue"),
			DisplayText("FailedAt").Label("Failed").DateTime(seconds),
			DisplayText("ID").Label("Job ID").Copyable(),
			DisplayText("Error").ColumnSpanFull().Copyable().Attributes(verbatim),
		),
		FormCard("Payload").
			Description("The fields the job was dispatched with.").
			VisibleFn(func(ctx FieldContext) (bool, error) { return s.payload.Allows(ctx) }).
			Schema(
				DisplayText("Data").Label("").Copyable().Attributes(verbatim).
					Placeholder("Laravel can't read this job's payload.").
					StateFn(func(ctx FieldContext) (string, error) {
						if ctx.Model == nil {
							return "", nil
						}
						return ctx.Model.data(), nil
					}),
			),
	)
}

// seconds is Iridium's DateTime layout with seconds, as the app's log has them.
const seconds = "2 Jan 2006, 15:04:05"

// wrapped lets a cell's text take more than one line.
var wrapped = templ.Attributes{"style": "white-space: normal; min-width: 14rem"}

// verbatim shows text as it is: its line breaks and indentation, in a
// monospace font. Iridium's stylesheet has no class for the first.
var verbatim = templ.Attributes{"class": "font-mono text-xs", "style": "white-space: pre-wrap"}
