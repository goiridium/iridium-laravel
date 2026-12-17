package panels

import (
	"context"
	"net/http"

	"github.com/goiridium/iridium-icons/icon/icons"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/layout/menu"
	"github.com/goiridium/iridium/core/page/example"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/network/middleware"

	"go.laravel.com/model"

	"github.com/goiridium/iridium-laravel/laraveldriver"
	"github.com/goiridium/iridium-laravel/resources/failed_job_resource"
	"github.com/goiridium/iridium-laravel/resources/workflow_run_resource"

	"app/iridium/resources/post_resource"
	"app/models"
	"app/policies"
	"app/workflows"
)

// NewAdminPanel builds the admin panel, served under /admin. Serve it from
// your main, with a config that sets AppKey, AppEncryptionKey and AppEnv:
//
//	mux := http.NewServeMux()
//	app, err := iridium.NewApp(cfg)
//	if err == nil {
//		err = app.RegisterPanels(panels.NewAdminPanel(mux)).Serve(mux)
//	}
func NewAdminPanel(mux *http.ServeMux) *panel.Panel {
	p := panel.New(mux).
		ID("admin").
		Path("admin").
		PanelItems(
			example.GetDefaultDashboard(),
			post_resource.New(posts()),
			failed_job_resource.New(policies.ManageQueues(),
				failed_job_resource.ShowPayload(policies.ManageQueues())).
				NavGroup("System"),
			workflow_run_resource.New(policies.ManageQueues(),
				workflow_run_resource.Workflows(workflows.All...),
				workflow_run_resource.ShowData(policies.ManageQueues())).
				NavGroup("System"),
		).
		// Every route of the panel, the login page included: recovery from
		// panics, the security headers and CSRF protection. Iridium mounts no
		// middleware on its own. config.CSPMode needs
		// SecurityHeadersCSP in place of SecurityHeaders: it gives each
		// request the nonce that mode needs and sends the policy. Without it
		// htmx refuses to run and nothing in the panel responds.
		Middleware(
			middleware.Recovery,
			middleware.SecurityHeaders,
			middleware.CSRF,
		).
		PanelMiddleware(
			middleware.Compression,
			middleware.Spa,
			middleware.ErrorPages,
		)

	// Everyone must sign in. Users sign in with Laravel's session
	// (iridiumlaravel.SignInWithLaravel in bootstrap/app.go), so guests go to
	// the plugin's sign-in page at /admin/login, and come back here.
	p.AuthMiddleware(middleware.RequireUserAccount)
	p.UserMenu(userMenu())

	return p
}

// posts is the driver of the panel's posts: each user finds only the posts
// policies.ViewPost lets them see.
func posts() *laraveldriver.Driver[models.Post] {
	return laraveldriver.New[models.Post]().
		WithQueryContext(func(ctx context.Context, q *model.Builder[models.Post]) *model.Builder[models.Post] {
			return q.Scope(models.VisibleTo(models.CurrentUser(ctx)))
		})
}

// userMenu shows the signed-in user's name, and logs out of the app: Iridium
// clears its own cookies and sends the browser to a signed link that ends
// the Laravel session.
func userMenu() *menu.MenuResolvable[*ctxpanel.PanelMenu, any] {
	return panel.NewUserMenu().
		LabelFn(func(ctx *ctxpanel.PanelMenu) (string, error) {
			if u, ok := ctx.UserAs[*models.User](); ok {
				return u.Name, nil
			}
			return "", nil
		}).
		Actions(
			panel.NewMenuAction("logout").Label("Log out").Icon(icons.LogOut).
				Callback(func(ctx *ctxpanel.PanelMenu) error { return ctx.LogoutUser() }),
		)
}
