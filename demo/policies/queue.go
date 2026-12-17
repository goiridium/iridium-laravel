package policies

import (
	"context"

	"go.laravel.com/auth"

	"app/models"
)

// ManageQueues lets admins see the failed jobs and the workflow runs in the
// admin panel, their data included, and retry, delete and cancel them.
func ManageQueues() auth.Ability[models.User] {
	return orAdmin(func(context.Context, *models.User) error {
		return auth.Deny("Only admins manage the queues.")
	})
}
