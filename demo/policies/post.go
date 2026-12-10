// Package policies holds the app's Laravel policies. The admin panel checks
// them through iridiumlaravel's Page, Record, Row and Bulk.
package policies

import (
	"context"

	"go.laravel.com/auth"

	"app/models"
)

// ViewAnyPost lets users with a verified email address see the posts.
func ViewAnyPost() auth.Ability[models.User] {
	return orAdmin(func(_ context.Context, user *models.User) error {
		if user.EmailVerifiedAt == nil {
			return auth.Deny("Verify your email address to see the posts.")
		}
		return nil
	})
}

// ViewPost lets users see a published post, and the author their drafts.
// models.VisibleTo is the same rule as a query.
func ViewPost(post *models.Post) auth.Ability[models.User] {
	return orAdmin(func(_ context.Context, user *models.User) error {
		return auth.Allow(post.Published || post.WrittenBy(user))
	})
}

// CreatePost lets users with a verified email address write posts.
func CreatePost() auth.Ability[models.User] {
	return ViewAnyPost()
}

// UpdatePost lets authors change their own posts.
func UpdatePost(post *models.Post) auth.Ability[models.User] {
	return orAdmin(func(_ context.Context, user *models.User) error {
		if !post.WrittenBy(user) {
			return auth.Deny("You do not own this post.")
		}
		return nil
	})
}

// DeletePost lets authors delete their own posts.
func DeletePost(post *models.Post) auth.Ability[models.User] {
	return UpdatePost(post)
}

// orAdmin allows admins anything ability covers.
func orAdmin(ability auth.Ability[models.User]) auth.Ability[models.User] {
	return func(ctx context.Context, user *models.User) error {
		if user.IsAdmin {
			return nil
		}
		return ability(ctx, user)
	}
}
