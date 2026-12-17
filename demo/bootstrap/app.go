package bootstrap

import (
	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	iridiumlaravel "github.com/goiridium/iridium-laravel"

	"app/commands"
	"app/database/migrations"
	"app/database/schema"
	"app/database/seeders"
	"app/iridium/panels"
	"app/jobs"
	"app/listeners"
	"app/models"
	"app/resources"
	"app/routes"
	"app/services"
	"app/workflows"
)

func Options() laravel.Options {
	return laravel.Options{
		Routes: laravel.Routes{
			Web:      routes.Web,
			API:      routes.API,
			Channels: routes.Channels,
			Health:   "/up",
		},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			m.Web.Append(auth.Session[models.User]{})

			m.Web.Append(inertia.Middleware{
				Share:     share,
				ErrorPage: "Error",
			})
		},
		Views: resources.Views,

		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: migrations.All,
		Schema:     schema.Dumps,
		Seeders:    seeders.All,

		Commands:  commands.All,
		Schedule:  commands.Schedule,
		Listeners: listeners.All,
		Jobs:      jobs.All,
		Workflows: workflows.All,

		Services: laravel.BuildServices(services.New),

		Packages: []laravel.Package{admin},
	}
}

// admin serves the Iridium admin panel at /admin on Laravel's router. Its
// resources read and write the app's models through laraveldriver, and its
// users sign in with Laravel's session (auth.Session above), on the sign-in
// page the plugin serves at /admin/login. RelayDatabase carries its live
// updates (listeners.All) from queue workers, commands and other servers to
// every server's browsers. Notifications gives its users an inbox, in the
// iridium_notifications table, which finished bulk actions write to.
var admin = iridiumlaravel.New(panels.NewAdminApp).SignInWithLaravel[models.User]().RelayDatabase().Notifications()

// Admin is the plugin serving the admin panel, for tests that reach its
// Iridium app (Admin().App()).
func Admin() *iridiumlaravel.Plugin { return admin }

func share(r *web.Request) (inertia.Props, error) {
	return inertia.Props{
		"name":   config.From(r).App.Name,
		"status": r.Session().Get("status"),
	}, nil
}
