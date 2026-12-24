// Package ui serves the REST API of api/openapi.yaml and the Omnigrex UI to
// the people that an authentication proxy signs in (decision 0111).
package ui

import (
	"io/fs"
	"net/http"

	"github.com/jozala/omnigrex/internal/coordinator"
)

// Identity says who makes a request (UI-Q19).
type Identity struct {
	// UserHeader, NameHeader, and EmailHeader are the headers in which the
	// authentication proxy names the person.
	UserHeader, NameHeader, EmailHeader string
	// SingleUser is the fixed person who makes every request, whatever its
	// headers say, or "" to take the person from the headers.
	SingleUser string
}

// Config is what the handler serves.
type Config struct {
	Coordinator *coordinator.Coordinator
	Identity    Identity
	// Application is the built application, with its index.html at the root,
	// or nil when the binary was built without it.
	Application fs.FS
}

// NewHandler returns the handler of the UI's listener.
func NewHandler(Config) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		http.Error(response, "not implemented", http.StatusNotImplemented)
	})
}
