package models

import (
	"cmp"
	"context"
	"os"
	"path"
	"strconv"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/model"
)

// Post is a Laravel model, which the admin panel reads and writes through
// laraveldriver, on Laravel's own database pool.
type Post struct {
	model.Model

	ID        int64     `json:"id"`
	UserID    *int64    `json:"user_id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Published bool      `json:"published"`
	Image     string    `json:"image"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ImagesDir is the directory, on ImagesDisk, that holds posts' images.
const ImagesDir = "posts"

// ImagesDisk is the Laravel disk posts' images are stored on: public, or the
// disk POST_IMAGES_DISK names, such as s3.
func ImagesDisk() string { return cmp.Or(os.Getenv("POST_IMAGES_DISK"), "public") }

// ImagePath is the path of the post's image on ImagesDisk, as Laravel's
// storage takes it.
func (p Post) ImagePath() string { return path.Join(ImagesDir, p.Image) }

// Creating makes the signed-in user the author of a new post that has none,
// so a post created in the admin panel is its user's.
func (p *Post) Creating(ctx context.Context) error {
	if p.UserID != nil {
		return nil
	}
	if id := auth.ID(ctx); id != "" {
		author, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return err
		}
		p.UserID = &author
	}
	return nil
}

// WrittenBy reports whether user is the post's author.
func (p *Post) WrittenBy(user *User) bool {
	return user != nil && p.UserID != nil && *p.UserID == user.ID
}

// VisibleTo is the posts user may see: every post for an admin, and
// otherwise the published posts and the user's own.
func VisibleTo(user *User) func(*model.Builder[Post]) *model.Builder[Post] {
	return func(q *model.Builder[Post]) *model.Builder[Post] {
		if user != nil && user.IsAdmin {
			return q
		}
		return q.WhereGroup(func(q *model.Builder[Post]) *model.Builder[Post] {
			q = q.WhereEq("published", true)
			if user != nil {
				q = q.OrWhereEq("user_id", user.ID)
			}
			return q
		})
	}
}
