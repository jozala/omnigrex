package ui

import "net/http"

// The operations that move a Work Item forward (M9 slice U4) are not built yet.

// actions answers listActions.
func (handler handler) actions(response http.ResponseWriter, _ *http.Request) { notBuilt(response) }

// runAction answers runAction.
func (handler handler) runAction(response http.ResponseWriter, _ *http.Request) { notBuilt(response) }

// resume answers resumeWork.
func (handler handler) resume(response http.ResponseWriter, _ *http.Request) { notBuilt(response) }

// closeWorkItem answers closeWorkItem.
func (handler handler) closeWorkItem(response http.ResponseWriter, _ *http.Request) {
	notBuilt(response)
}

// reopen answers reopenWorkItem.
func (handler handler) reopen(response http.ResponseWriter, _ *http.Request) { notBuilt(response) }

// submitReview answers submitReview.
func (handler handler) submitReview(response http.ResponseWriter, _ *http.Request) {
	notBuilt(response)
}

func notBuilt(response http.ResponseWriter) {
	refuse(response, http.StatusNotImplemented, "Omnigrex cannot do this yet.")
}
