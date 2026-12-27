package ui

import "net/http"

// The types below are the schemas of api/openapi.yaml.

type inbox struct {
	Entries []inboxEntry `json:"entries"`
}

type inboxEntry struct {
	WorkItem workItem        `json:"work_item"`
	Needed   []timelineEntry `json:"needed"`
}

// inbox answers getInbox.
func (handler handler) inbox(response http.ResponseWriter, request *http.Request) {
	involving := ""
	switch request.URL.Query().Get("involving_me") {
	case "true":
		involving = personOf(request).ID
	case "", "false":
	default:
		refuse(response, http.StatusBadRequest, "involving_me is true or false.")
		return
	}
	items, err := handler.coordinator.Inbox(request.Context(), involving)
	if err != nil {
		handler.refuseFailed(response, request, "read the inbox", err)
		return
	}
	shown := inbox{Entries: make([]inboxEntry, 0, len(items))}
	for _, item := range items {
		entry := inboxEntry{WorkItem: workItemOf(item.WorkItem), Needed: make([]timelineEntry, 0, len(item.Needed))}
		for _, needed := range item.Needed {
			entry.Needed = append(entry.Needed, timelineEntryOf(needed))
		}
		shown.Entries = append(shown.Entries, entry)
	}
	answer(response, http.StatusOK, shown)
}
