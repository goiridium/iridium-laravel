package jobs

import (
	"context"
	"fmt"
	"log/slog"

	"go.laravel.com/model"

	"app/models"
)

// SharePost shares a published post on a channel. A draft fails it, for the
// admin panel's Failed jobs page: publish the post, then retry the job there.
type SharePost struct {
	PostID  int64  `json:"post_id"`
	Channel string `json:"channel"`
}

func (j SharePost) Handle(ctx context.Context) error {
	post, err := model.Find[models.Post](ctx, j.PostID)
	if err != nil {
		return err
	}
	if !post.Published {
		return fmt.Errorf("%q isn't published, so it can't be shared on %s", post.Title, j.Channel)
	}
	slog.InfoContext(ctx, "shared a post", "post_id", post.ID, "channel", j.Channel)
	return nil
}
