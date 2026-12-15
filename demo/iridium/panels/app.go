package panels

import (
	"net/http"

	"github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/iridium"
)

// NewAdminApp is the Iridium app the github.com/goiridium/iridium-laravel package serves.
func NewAdminApp(mux *http.ServeMux, cfg *config.IridiumConfig) (*iridium.IridiumApp, error) {
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(NewAdminPanel(mux)), nil
}
