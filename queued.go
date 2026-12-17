package iridiumlaravel

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.laravel.com/log"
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

const (
	// doneAttribute is the workflow attribute StartWorkflow keeps Done in, as
	// JSON. A Done too long for it goes in a hidden context value of the same
	// name, which a run carries at any length, and the attribute is
	// doneInContext. The attribute still says whose Done it is: the workflows
	// a run's steps start inherit its context, but not its attributes.
	doneAttribute = "iridium.done"
	doneInContext = "context"
	// attributeLength is how many characters Laravel's table keeps of an
	// attribute's value. A string has at least as many bytes.
	attributeLength = 255
)

// StartWorkflow starts wf, as workflow.Start does. When the run completes,
// done.UserID is told done.Title; when it fails or is cancelled,
// done.Failed. Either way done.Refresh refreshes.
func StartWorkflow(ctx context.Context, wf any, done Done) (workflow.RunID, error) {
	encoded, err := json.Marshal(done)
	if err != nil {
		return "", fmt.Errorf("iridium: StartWorkflow's Done: %w", err)
	}
	kept := string(encoded)
	if len(kept) > attributeLength {
		// As JSON already: Laravel's encoder refuses text that isn't valid
		// UTF-8, such as a title cut inside a character.
		ctx = log.WithHidden(ctx, doneAttribute, json.RawMessage(encoded))
		kept = doneInContext
	}
	return workflow.Attribute(doneAttribute, kept).Start(ctx, wf)
}

// runCompleted, runFailed and runCancelled listen for the end of a run, with
// the context values it started with.
func runCompleted(ctx context.Context, e workflow.RunCompleted) error {
	return runEnded(ctx, e.RunID, e.Workflow, true)
}

func runFailed(ctx context.Context, e workflow.RunFailed) error {
	return runEnded(ctx, e.RunID, e.Workflow, false)
}

func runCancelled(ctx context.Context, e workflow.RunCancelled) error {
	return runEnded(ctx, e.RunID, e.Workflow, false)
}

// runEnded tells StartWorkflow's Done how its run ended.
func runEnded(ctx context.Context, id workflow.RunID, name string, ok bool) error {
	info, found, err := workflow.Find(ctx, id)
	if err != nil || !found {
		return reported(ctx, err)
	}
	kept, started := info.Attributes[doneAttribute]
	if !started {
		return nil
	}
	encoded := json.RawMessage(kept)
	if kept == doneInContext {
		encoded, _ = log.Hidden[json.RawMessage](ctx, doneAttribute)
	}
	var done Done
	if err := json.Unmarshal(encoded, &done); err != nil {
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
