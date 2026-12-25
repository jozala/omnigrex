package ui

import "net/http"

// events answers streamEvents.
func (handler handler) events(response http.ResponseWriter, _ *http.Request) {
	refuse(response, http.StatusNotImplemented, "Omnigrex cannot tell yet what changes.")
}
