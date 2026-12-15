package iridiumlaravel

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	laravel "go.laravel.com"
	"go.laravel.com/queue"
	"go.laravel.com/workflow"

	"github.com/goiridium/iridium/core/notification"
)

// Done says what happens when work a panel queued finishes: who is told, in
// their inbox (with Plugin.Notifications) and as a toast, and which
// components refresh.
type Done struct {
	// UserID is the ID of the user of the panels to tell, such as the one
	// who started the work (their GetID); "" tells nobody.
	UserID string `json:"user_id,omitempty"`
	// Title tells them the work succeeded, such as "Published 12 posts".
	Title string `json:"title"`
	// Failed tells them it failed; the default names the batch or workflow.
	// Laravel reports the error itself.
	Failed string `json:"failed,omitempty"`
	// Refresh are the FEIDs to refresh, as for Refresh, when it ends either
	// way.
	Refresh []string `json:"refresh,omitempty"`
}

// DispatchBatch dispatches jobs as a batch named name, as queue.NewBatch
// does. When every job has succeeded, done.UserID is told done.Title; when
// one fails for good, done.Failed. Either way done.Refresh refreshes.
// The jobs carry IDs, not models, and are registered in laravel.Options.Jobs.
//
//	iridiumlaravel.DispatchBatch(ctx, "Publish posts", publishJobs, iridiumlaravel.Done{
//		UserID: me.GetID(), Title: "Published 3 posts", Refresh: []string{"posts"},
//	})
func DispatchBatch(ctx context.Context, name string, jobs []any, done Done) (queue.BatchID, error) {
	return queue.NewBatch(jobs...).Name(name).Then(batchSucceeded{Done: done}).Catch(batchFailed{Done: done}).Dispatch(ctx)
}

// batchSucceeded and batchFailed are DispatchBatch's callbacks, which the
// plugin registers as jobs.
type batchSucceeded struct {
	Done Done `json:"done"`
}

type batchFailed struct {
	Done Done `json:"done"`
}

func (c batchSucceeded) Then(ctx context.Context, batch *queue.Batch) error {
	return finished(ctx, c.Done, true, batch.Name)
}

func (c batchFailed) Catch(ctx context.Context, batch *queue.Batch, _ error) error {
	return finished(ctx, c.Done, false, batch.Name)
}

// doneAttribute is the workflow attribute StartWorkflow keeps Done in.
const doneAttribute = "iridium.done"

// StartWorkflow starts wf, as workflow.Start does. When the run completes,
// done.UserID is told done.Title; when it fails or is cancelled,
// done.Failed. Either way done.Refresh refreshes.
func StartWorkflow(ctx context.Context, wf any, done Done) (workflow.RunID, error) {
	encoded, err := json.Marshal(done)
	if err != nil {
		return "", fmt.Errorf("iridium: StartWorkflow's Done: %w", err)
	}
	return workflow.Attribute(doneAttribute, string(encoded)).Start(ctx, wf)
}

// workflowListeners tell StartWorkflow's Done how its run ended.
var workflowListeners = []laravel.Listener{
	laravel.Listen(func(ctx context.Context, e workflow.RunCompleted) error {
		return runEnded(ctx, e.RunID, e.Workflow, true)
	}),
	laravel.Listen(func(ctx context.Context, e workflow.RunFailed) error {
		return runEnded(ctx, e.RunID, e.Workflow, false)
	}),
	laravel.Listen(func(ctx context.Context, e workflow.RunCancelled) error {
		return runEnded(ctx, e.RunID, e.Workflow, false)
	}),
}

func runEnded(ctx context.Context, id workflow.RunID, name string, ok bool) error {
	info, found, err := workflow.Find(ctx, id)
	if err != nil || !found {
		return reported(ctx, err)
	}
	raw, started := info.Attributes[doneAttribute]
	if !started {
		return nil
	}
	var done Done
	if err := json.Unmarshal([]byte(raw), &done); err != nil {
		return reported(ctx, fmt.Errorf("iridium: workflow run %s's Done: %w", id, err))
	}
	return finished(ctx, done, ok, name)
}

// finished tells done's user how the work named name ended, and refreshes
// done's components.
func finished(ctx context.Context, done Done, ok bool, name string) error {
	var tell error
	if done.UserID != "" {
		m := Message{Title: done.Title, Type: string(notification.Success), Toast: true}
		if !ok {
			m = Message{Title: cmp.Or(done.Failed, cmp.Or(name, "The work")+" failed"), Type: string(notification.Danger), Toast: true}
		}
		m.Inbox = notification.CentreFrom(appContext(ctx)) != nil
		if m.Title != "" {
			tell = deliver(ctx, done.UserID, m)
		}
	}
	return errors.Join(tell, Refresh(ctx, done.Refresh...))
}

// Progress is job middleware that refreshes feids after each run of the job,
// so a table shows a batch's work as it lands. A failed refresh is
// reported, and the job's own error stands:
//
//	func (PublishPost) Middleware() []queue.Middleware {
//		return []queue.Middleware{iridiumlaravel.Progress("posts")}
//	}
func Progress(feids ...string) queue.Middleware {
	return func(ctx context.Context, next func(ctx context.Context) error) error {
		err := next(ctx)
		_ = reported(ctx, Refresh(ctx, feids...))
		return err
	}
}
