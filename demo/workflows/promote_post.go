package workflows

import (
	"context"
	"fmt"
	"time"

	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/workflow"

	"app/jobs"
	"app/models"
)

// PromotePost shares a published post, gives its readers a day, then shares
// it once more. A draft fails the run, until it is published and the run
// retried.
type PromotePost struct {
	PostID int64 `json:"post_id"`
}

func (p PromotePost) Handle(run *workflow.Run) error {
	if err := run.Do("check the post", p.check); err != nil {
		return err
	}
	if err := run.Do("share the news", p.share("newsletter")); err != nil {
		return err
	}
	if err := run.Sleep(24*time.Hour, workflow.Named("give readers a day")); err != nil {
		return err
	}
	return run.Do("share a reminder", p.share("social"))
}

func (p PromotePost) check(ctx context.Context) error {
	post, err := model.Find[models.Post](ctx, p.PostID)
	if err != nil {
		return err
	}
	if !post.Published {
		return workflow.Fatal(fmt.Errorf("%q isn't published yet", post.Title))
	}
	return nil
}

func (p PromotePost) share(channel string) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := queue.Dispatch(ctx, jobs.SharePost{PostID: p.PostID, Channel: channel})
		return err
	}
}
