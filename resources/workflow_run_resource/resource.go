//go:generate go run github.com/goiridium/iridium/cmd/alias -type=WorkflowRun -source=resources/workflow_run_resource/workflow_run.go

// Package workflow_run_resource is an admin page of the app's workflow runs,
// with what workflow:list, workflow:show, workflow:retry and workflow:cancel
// do: it lists the runs, shows each with its steps, retries failed ones and
// cancels unfinished ones.
//
//	panel.PanelItems(workflow_run_resource.New(policies.ManageQueues(),
//		workflow_run_resource.Workflows(workflows.All...)).NavGroup("System"))
//
// New, Workflows and ShowData are what an app uses. The package's other
// helpers (Table, Form, TextColumn, ...) are Iridium's generated ones, for the
// package itself.
package workflow_run_resource

import (
	"context"
	"reflect"
	"strings"
	"time"

	"github.com/a-h/templ"
	"go.laravel.com/workflow"

	"github.com/goiridium/iridium-icons/icon/icons"
	"github.com/goiridium/iridium/core/collections"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/enum"
	"github.com/goiridium/iridium/core/field/display"
	"github.com/goiridium/iridium/core/resource"

	"github.com/goiridium/iridium-laravel/internal/gate"
)

// Option changes what the pages of New show.
type Option func(*settings)

type settings struct {
	manage    gate.Check
	data      gate.Check // nil shows inputs and outputs to nobody
	workflows []collections.Pair[string, string]
}

// New is the section of the app's workflow runs: a table of them, the newest
// first, and a page for each with its steps. Add it to a panel with
// PanelItems.
//
// The ability names who may see the pages, and retry and cancel the runs.
// Every page and action checks it, as iridiumlaravel.Allows does: anyone else
// is refused, and has no sidebar entry. New panics without one.
//
// The table loads more as it scrolls, up to 1,000 runs, and refreshes every
// 10 seconds. Its filters reach older runs: see Workflows.
//
// What a run was started with and what it returned are left out, since they
// can hold personal data: see ShowData. Attributes and errors are always
// shown, and can hold some too.
func New[U any, A ~func(context.Context, *U) error](ability A, options ...Option) *resource.BaseResource[WorkflowRun] {
	s := settings{manage: gate.Ability("workflow_run_resource.New", ability)}
	for _, option := range options {
		option(&s)
	}
	view := ViewPage(details(s)).
		TitleFn(func(ctx *ctxpanel.PanelPageRecord[WorkflowRun]) (string, error) { return ctx.Model.Workflow, nil }).
		Description("A run of the workflow.").
		HeaderActions(retryRecord(s), cancelRecord(s))
	list := ListPage(listTable(s).ClickRecordPage(view)).
		Title("Workflow runs").
		Description("What the app's workflows are doing, and did.").
		ContentSize(enum.PageSizeFull).
		NavHidden() // the resource's own entry opens it

	return Resource("Workflow runs").
		NavIcon(icons.Workflow).
		Authorize(gate.For[*ctxpanel.PanelPage](s.manage)).
		Pages(list, view)
}

// Workflows filters the table by workflow. Give it the app's workflows, as
// laravel.Options.Workflows has them:
//
//	workflow_run_resource.Workflows(workflows.All...)
func Workflows(workflows ...any) Option {
	return func(s *settings) {
		for _, w := range workflows {
			name := registeredName(w)
			s.workflows = append(s.workflows, collections.Option(name, label(name)))
		}
	}
}

// registeredName is the name Laravel registers a workflow under, which it
// doesn't export: its WorkflowName, or else its type with its package path.
func registeredName(w any) string {
	if named, ok := w.(interface{ WorkflowName() string }); ok {
		return named.WorkflowName()
	}
	typ := reflect.TypeOf(w)
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	return typ.PkgPath() + "." + typ.Name()
}

// ShowData shows what a run was started with and what it returned, on its
// page, to the users an ability allows, besides New's:
//
//	workflow_run_resource.New(policies.ManageQueues(), workflow_run_resource.ShowData(policies.ReadPayloads()))
//
// Without it nobody sees them.
func ShowData[U any, A ~func(context.Context, *U) error](ability A) Option {
	show := gate.Ability("workflow_run_resource.ShowData", ability)
	return func(s *settings) { s.data = show }
}

// The table's filters, as the driver knows them.
const (
	statusFilter   = "Status"
	workflowFilter = "Workflow"
)

// seconds is Iridium's DateTime layout with seconds, which short runs need.
const seconds = "2 Jan 2006, 15:04:05"

func listTable(s settings) *WorkflowRunTable {
	t := Table(Driver()).ID("workflow-runs").
		Columns(
			TextColumn("Workflow"),
			BadgeColumn("Status").VariantFn(func(ctx TableCellContext) (display.BadgeVariant, error) {
				return variant(ctx.Model.Status), nil
			}),
			TextColumn("Attributes").Limit(100).
				StateFn(func(_ string, ctx TableCellContext) (string, error) { return ctx.Model.attributes(), nil }),
			TextColumn("CreatedAt").Label("Started").DateTime(seconds),
			TextColumn("FinishedAt").Label("Finished").DateTime(seconds),
		).
		Filters(SelectFilter(statusFilter).Options(statuses()).Placeholder("Any status").Pinned()).
		InfiniteScroll().
		PerPage(50).
		PollInterval(10*time.Second).
		EmptyMessage("No workflow runs found.").
		RowActions(retryRow(s), cancelRow(s)).
		// Rows without a button are as tall as the others, so the rows below
		// stay put when a run ends and its button goes.
		RowAttributes(templ.Attributes{"style": "height: 3.1rem"})
	if len(s.workflows) > 0 {
		t.Filters(SelectFilter(workflowFilter).Options(s.workflows).Placeholder("Any workflow").Pinned())
	}
	return t
}

func statuses() []collections.Pair[string, string] {
	var options []collections.Pair[string, string]
	for _, status := range []workflow.Status{
		workflow.Pending, workflow.Running, workflow.Waiting, workflow.Completed, workflow.Failed, workflow.Cancelled,
	} {
		name := string(status)
		options = append(options, collections.Option(name, strings.ToUpper(name[:1])+name[1:]))
	}
	return options
}

// variant is the badge of a run's or a step's status.
func variant(status workflow.Status) display.BadgeVariant {
	switch status {
	case workflow.Completed:
		return display.BadgeSuccess
	case workflow.Failed:
		return display.BadgeDestructive
	case workflow.Cancelled:
		return display.BadgeOutline
	case workflow.Running:
		return display.BadgeInfo
	case workflow.Waiting:
		return display.BadgeWarning
	}
	return display.BadgeSecondary
}

func details(s settings) *WorkflowRunForm {
	badge := func(status string, _ FieldContext) (display.BadgeVariant, error) {
		return variant(workflow.Status(status)), nil
	}
	return Form(Driver()).Schema(
		FormCard("Run").SchemaColumns(map[string]int{"xs": 1, "md": 3}).Schema(
			DisplayBadge("Status").VariantFn(badge),
			DisplayText("Queue"),
			DisplayText("ID").Label("Run ID").Copyable(),
			DisplayText("CreatedAt").Label("Started").DateTime(seconds),
			DisplayText("FinishedAt").Label("Finished").DateTime(seconds).Placeholder("Not yet"),
			DisplayText("WakeAt").Label("Wakes").DateTime(seconds).
				VisibleFn(when(func(r *WorkflowRun) bool { return !r.WakeAt.IsZero() })),
			DisplayText("Error").ColumnSpanFull().Copyable().Attributes(verbatim).
				LabelFn(func(ctx FieldContext) (string, error) {
					if ctx.Model != nil && ctx.Model.Status == workflow.Cancelled {
						return "Reason", nil
					}
					return "Error", nil
				}).
				VisibleFn(when(func(r *WorkflowRun) bool { return r.Error != "" })),
			DisplayText("Purged").Label("Data").ColumnSpanFull().
				StateFn(func(FieldContext) (string, error) {
					return "Deleted when the run ended, with its errors, as the app asked when it started the run.", nil
				}).
				VisibleFn(when(func(r *WorkflowRun) bool { return r.purged })),
			DisplayKeyValue("Attributes").KeyLabel("Name").ColumnSpanFull().
				VisibleFn(when(func(r *WorkflowRun) bool { return len(r.Attributes) > 0 })),
		),
		FormCard("Steps").Schema(
			DisplayRepeater("Steps").Label("").Placeholder("The run hasn't reached a step.").
				SchemaColumns(map[string]int{"xs": 2, "md": 5}).
				Schema(
					DisplayText("Name"),
					DisplayText("Kind"),
					DisplayBadge("Status").VariantFn(badge),
					DisplayText("Tries").Placeholder("–"),
					DisplayText("Took").Placeholder("–"),
					DisplayText("Error").ColumnSpanFull().Attributes(verbatim).
						VisibleFn(func(ctx FieldContext) (bool, error) {
							failure, err := ctx.GetArr("Error")
							return strings.Join(failure, "") != "", err
						}),
				),
		),
		FormCard("Data").
			Description("What the run was started with, and what it returned.").
			VisibleFn(func(ctx FieldContext) (bool, error) {
				if ctx.Model == nil || ctx.Model.purged {
					return false, nil
				}
				return s.data.Allows(ctx)
			}).
			Schema(
				DisplayText("Input").Copyable().Attributes(verbatim).
					StateFn(state(func(r *WorkflowRun) string { return indented(r.input) })),
				DisplayText("Output").Copyable().Attributes(verbatim).Placeholder("None").
					StateFn(state(func(r *WorkflowRun) string { return indented(r.output) })),
			),
	)
}

// when is a field's VisibleFn that asks about the run.
func when(is func(*WorkflowRun) bool) func(FieldContext) (bool, error) {
	return func(ctx FieldContext) (bool, error) { return ctx.Model != nil && is(ctx.Model), nil }
}

// state is a field's StateFn that reads the run.
func state(of func(*WorkflowRun) string) func(FieldContext) (string, error) {
	return func(ctx FieldContext) (string, error) {
		if ctx.Model == nil {
			return "", nil
		}
		return of(ctx.Model), nil
	}
}

// verbatim shows text as it is: its line breaks and indentation, in a
// monospace font. Iridium's stylesheet has no class for the first.
var verbatim = templ.Attributes{"class": "font-mono text-xs", "style": "white-space: pre-wrap"}
