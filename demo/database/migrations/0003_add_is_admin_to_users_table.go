package migrations

import (
	"context"

	"go.laravel.com/schema"
)

// addIsAdminToUsersTable marks the users who may do anything in the admin
// panel (see policies).
func addIsAdminToUsersTable(ctx context.Context) error {
	return schema.Alter(ctx, "users", func(table *schema.Blueprint) {
		table.Boolean("is_admin").Default(false)
	})
}
