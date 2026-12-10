package routes

import (
	"go.laravel.com/auth"
	"go.laravel.com/model"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/goiridium/iridium/network/sse"

	"app/models"
)

// spike routes probe how Laravel and Iridium share data and users.
func spike(route *routing.Router) {
	// Laravel reads rows Iridium wrote.
	route.Get("/spike/posts", func(r *web.Request) *web.Response {
		posts, err := model.Query[models.Post]().Get(r)
		if err != nil {
			return web.JSON(map[string]string{"error": err.Error()})
		}
		return web.JSON(posts)
	})
	// A Laravel write refreshes the posts table open in Iridium.
	route.Get("/spike/touch", func(r *web.Request) *web.Response {
		p := models.Post{Title: "Written by a Laravel handler", Body: "model.Create, then Iridium's SSE broker."}
		if err := model.Create(r, &p); err != nil {
			return web.JSON(map[string]string{"error": err.Error()})
		}
		sse.GlobalBroker.UpdateByFEID("posts")
		return web.JSON(p)
	})
	// Who Laravel thinks is signed in.
	route.Get("/spike/whoami", func(r *web.Request) *web.Response {
		return web.JSON(map[string]any{"laravel_user": auth.ID(r)})
	})
}
