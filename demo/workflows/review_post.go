package workflows

import (
	"context"
	"strings"

	"go.laravel.com/model"
	"go.laravel.com/workflow"

	"app/models"
)

// ReviewPost reads a post for its editor.
type ReviewPost struct {
	PostID int64 `json:"post_id"`
}

// Review is what ReviewPost found.
type Review struct {
	Words    int  `json:"words"`
	HasImage bool `json:"has_image"`
}

func (p ReviewPost) Handle(run *workflow.Run) (Review, error) {
	words, err := run.Step("count the words", p.countWords)
	if err != nil {
		return Review{}, err
	}
	hasImage, err := run.Step("look for an image", p.hasImage)
	if err != nil {
		return Review{}, err
	}
	return Review{Words: words, HasImage: hasImage}, nil
}

func (p ReviewPost) countWords(ctx context.Context) (int, error) {
	post, err := model.Find[models.Post](ctx, p.PostID)
	return len(strings.Fields(post.Body)), err
}

func (p ReviewPost) hasImage(ctx context.Context) (bool, error) {
	post, err := model.Find[models.Post](ctx, p.PostID)
	return post.Image != "", err
}
