package migrations

import (
	"context"

	"go.laravel.com/schema"
)

// addUserIDToPostsTable gives each post its author. A deleted author's posts
// stay, without one.
func addUserIDToPostsTable(ctx context.Context) error {
	return schema.Alter(ctx, "posts", func(table *schema.Blueprint) {
		table.ForeignID("user_id").Nullable().Constrained().NullOnDelete()
	})
}
