package workflow_run_resource

import (
	"context"
	"errors"
	"fmt"

	"go.laravel.com/workflow"

	"github.com/goiridium/iridium/core/driver"
)

// listed is how many runs the table reaches: the newest, of those its filters
// select.
const listed = 1000

// Driver reads the workflow runs of the app whose request it serves.
//
// Laravel lists the newest runs of a status and a workflow, up to a limit. It
// has no way to start further down, to count them, to search them or to order
// them otherwise, so a page loads the runs above it too, and one more. Its
// Total is what it has read, so an infinitely scrolling table knows whether to
// go on, and its scrollbar grows on the way down.
func Driver() driver.IDriver[WorkflowRun] { return workflowRuns{} }

type workflowRuns struct{}

// errWrite answers a write: workflows make their own runs, and Laravel prunes
// them.
var errWrite = errors.New("workflow_run_resource: runs can't be created, changed or deleted, only retried and cancelled")

func (workflowRuns) Query(ctx context.Context, q driver.Query) (*driver.Page[WorkflowRun], error) {
	from := max(q.Offset, 0)
	to := from + max(q.Limit, 1)
	filter := workflow.Filter{Limit: min(to+1, listed)}
	for _, f := range q.Filters {
		switch f.Name {
		case statusFilter:
			filter.Status = workflow.Status(f.Get())
		case workflowFilter:
			filter.Workflow = f.Get()
		}
	}
	records, err := workflow.From(ctx).Store().List(ctx, filter)
	if err != nil {
		return nil, err
	}
	page := &driver.Page[WorkflowRun]{Total: int64(len(records))}
	for _, record := range records[min(from, len(records)):min(to, len(records))] {
		page.Models = append(page.Models, workflowRun(record))
	}
	return page, nil
}

// FindByID finds a run with its steps, as workflow:show does.
func (workflowRuns) FindByID(ctx context.Context, id string, _ ...string) (*WorkflowRun, error) {
	store := workflow.From(ctx).Store()
	record, found, err := store.Find(ctx, workflow.RunID(id))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("workflow run %q: %w", id, driver.ErrNotFound)
	}
	entries, err := store.Entries(ctx, record.ID)
	if err != nil {
		return nil, err
	}
	run := workflowRun(record, entries...)
	return &run, nil
}

func (workflowRuns) Create(context.Context, ...*WorkflowRun) ([]*WorkflowRun, error) {
	return nil, errWrite
}

func (workflowRuns) Update(context.Context, ...*WorkflowRun) ([]*WorkflowRun, error) {
	return nil, errWrite
}

func (workflowRuns) Upsert(context.Context, ...*WorkflowRun) ([]*WorkflowRun, error) {
	return nil, errWrite
}

func (workflowRuns) Delete(context.Context, ...*WorkflowRun) error { return errWrite }
