package migrations

import (
	"context"

	"go.laravel.com/schema"
)

// addImageToPostsTable gives each post an optional image: the file's name in
// the posts directory of its disk (models.ImagesDisk).
func addImageToPostsTable(ctx context.Context) error {
	return schema.Alter(ctx, "posts", func(table *schema.Blueprint) {
		table.String("image").Default("")
	})
}
