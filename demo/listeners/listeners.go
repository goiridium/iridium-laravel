package listeners

import (
	"slices"
	"strconv"

	laravel "go.laravel.com"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/resources/failed_job_resource"

	"app/models"
)

var All = slices.Concat(
	[]laravel.Listener{laravel.Listen(HandleExample), laravel.Listen(DeletePostImage)},
	// The admin panel's posts table (ID "posts") refreshes whenever a post
	// is saved or deleted, wherever: a request, a job, a command.
	iridiumlaravel.Live[models.Post]("posts"),
	// Its edit form (ID "post") warns its editor when the post changes
	// outside the panel.
	iridiumlaravel.Track[models.Post]("post", func(p models.Post) string { return strconv.FormatInt(p.ID, 10) }),
	// Its Failed jobs page refreshes whenever a job fails.
	failed_job_resource.Live(),
)
