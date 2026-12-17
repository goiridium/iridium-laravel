package seeders

import (
	"context"

	laravel "go.laravel.com"
	"go.laravel.com/hash"
	"go.laravel.com/model"

	"app/database/factories"
	"app/models"
)

var All = []laravel.Seeder{
	{Name: "database", Run: database, WithoutEvents: true},
	{Name: "queues", Run: queues},
}

func database(ctx context.Context) error {
	// _, err := factories.User.CreateMany(ctx, 10)

	password, err := hash.Make(ctx, "password")
	if err != nil {
		return err
	}
	// The admin may do anything in the admin panel; the author may see the
	// published posts and their own, and change only their own
	// (app/policies).
	admin, err := factories.User.Create(ctx, func(user *models.User) {
		user.Name = "Test User"
		user.Email = "test@example.com"
		user.Password = password
		user.IsAdmin = true
	})
	if err != nil {
		return err
	}
	author, err := factories.User.Create(ctx, func(user *models.User) {
		user.Name = "Ada Author"
		user.Email = "author@example.com"
		user.Password = password
	})
	if err != nil {
		return err
	}
	posts := []models.Post{
		{UserID: &admin.ID, Title: "Hello from Laravel", Published: true},
		{UserID: &admin.ID, Title: "Seeded by Laravel, edited by Iridium"},
		{UserID: &author.ID, Title: "Ada's first post", Published: true},
		{UserID: &author.ID, Title: "Ada's draft"},
	}
	for i := range posts {
		posts[i].Body = "Written by Laravel's seeder."
		if err := model.Create(ctx, &posts[i]); err != nil {
			return err
		}
	}
	return nil
}
