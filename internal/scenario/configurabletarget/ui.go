package configurabletarget

import (
	"io/fs"
	"net/http"

	"github.com/jozala/omnigrex/internal/ui"
)

// UI is a new handler of the UI's listener over the target's coordinator, as
// cmd/omnigrex composes it, with the address of the UI and the log of the
// deployment, and with application as the built application, or nil for none
// (M9 slices U1 and U3). Each call builds another one, so what two of them
// share is what Omnigrex stores.
func (operations Operations) UI(identity ui.Identity, application fs.FS) http.Handler {
	adapter := operations.adapter
	return ui.NewHandler(ui.Config{
		Coordinator: adapter.Coordinator(), Identity: identity, URL: adapter.platform.Deployment.UIAddress, Application: application,
		Logger: adapter.observed.logger(),
	})
}
