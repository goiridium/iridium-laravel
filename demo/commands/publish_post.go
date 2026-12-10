package commands

import (
	"context"
	"flag"
	"strconv"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/queue"

	"app/jobs"
)

// PublishPost publishes a post: on the queue, or in this command with --now.
type PublishPost struct {
	now bool
}

func (*PublishPost) Name() string        { return "posts:publish" }
func (*PublishPost) Description() string { return "Publish a post, on the queue or --now" }

func (*PublishPost) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "ID", Description: "The post's ID", Required: true}}
}

func (p *PublishPost) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&p.now, "now", false, "Publish it in this command instead of on the queue")
}

func (p *PublishPost) Run(ctx context.Context, c *console.Console) error {
	id, err := strconv.ParseInt(c.Args[0], 10, 64)
	if err != nil {
		return console.Usagef("the ID must be a number, not %q", c.Args[0])
	}
	job := jobs.PublishPost{PostID: id}
	if p.now {
		if err := job.Handle(ctx); err != nil {
			return err
		}
		c.Successf("Published post %d.", id)
		return nil
	}
	if _, err := queue.Dispatch(ctx, job); err != nil {
		return err
	}
	c.Successf("Queued post %d to be published.", id)
	return nil
}
