package seeders

import (
	"context"
	"strconv"

	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/workflow"

	"app/jobs"
	"app/models"
	"app/workflows"
)

// queues gives queue:work something to do with each post, for the admin
// panel's Failed jobs and Workflow runs pages: the drafts fail.
func queues(ctx context.Context) error {
	posts, err := model.Query[models.Post]().OrderBy("id").Get(ctx)
	if err != nil {
		return err
	}
	for _, post := range posts {
		if _, err := queue.Dispatch(ctx, jobs.SharePost{PostID: post.ID, Channel: "social"}); err != nil {
			return err
		}
		for _, w := range []any{workflows.ReviewPost{PostID: post.ID}, workflows.PromotePost{PostID: post.ID}} {
			if _, err := workflow.Attribute("post", strconv.FormatInt(post.ID, 10)).Start(ctx, w); err != nil {
				return err
			}
		}
	}
	return nil
}
