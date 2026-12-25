package ui

import "net/http"

// The operations that start work (M9 slice U5) are not built yet.

// repositories answers listRepositories.
func (handler handler) repositories(response http.ResponseWriter, _ *http.Request) {
	notStarting(response)
}

// workflows answers listWorkflows.
func (handler handler) workflows(response http.ResponseWriter, _ *http.Request) {
	notStarting(response)
}

// createWorkItem answers createWorkItem.
func (handler handler) createWorkItem(response http.ResponseWriter, _ *http.Request) {
	notStarting(response)
}

// editTexts answers editTexts.
func (handler handler) editTexts(response http.ResponseWriter, _ *http.Request) {
	notStarting(response)
}

// workflowStarts answers listWorkflowStarts.
func (handler handler) workflowStarts(response http.ResponseWriter, _ *http.Request) {
	notStarting(response)
}

// startWorkflow answers startWorkflow.
func (handler handler) startWorkflow(response http.ResponseWriter, _ *http.Request) {
	notStarting(response)
}

// createMirror answers createMirror.
func (handler handler) createMirror(response http.ResponseWriter, _ *http.Request) {
	notStarting(response)
}

// linkMirror answers linkMirror.
func (handler handler) linkMirror(response http.ResponseWriter, _ *http.Request) {
	notStarting(response)
}

func notStarting(response http.ResponseWriter) {
	refuse(response, http.StatusNotImplemented, "Omnigrex cannot do this yet.")
}
