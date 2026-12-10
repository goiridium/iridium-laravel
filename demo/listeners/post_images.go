package listeners

import (
	"context"

	"go.laravel.com/model"
	"go.laravel.com/storage"

	"app/models"
)

// DeletePostImage deletes a deleted post's image from its disk.
func DeletePostImage(ctx context.Context, e model.Deleted[models.Post]) error {
	if e.Model.Image == "" {
		return nil
	}
	return storage.Use(models.ImagesDisk()).Delete(ctx, e.Model.ImagePath())
}
