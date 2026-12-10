package jobs

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
)

// PublishPost publishes a post, on the queue. The admin panel's posts table
// refreshes in every browser showing it once the worker has saved it
// (listeners.All, and the plugin's RelayDatabase in bootstrap).
type PublishPost struct {
	PostID int64 `json:"post_id"`
}

func (j PublishPost) Handle(ctx context.Context) error {
	post, err := model.Find[models.Post](ctx, j.PostID)
	if err != nil {
		return err
	}
	return model.Update(ctx, &post, db.Values{"published": true})
}
