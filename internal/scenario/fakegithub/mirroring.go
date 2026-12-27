package fakegithub

// InjectOutage makes every call that matches one of faults fail, whatever
// their Times, until end is called, as GitHub fails while a part of its API
// is down. A call that an earlier fault matches is not theirs, as for
// InjectFault.
func (server *Server) InjectOutage(faults ...Fault) (end func()) {
	injected := make([]*injectedFault, 0, len(faults))
	server.mutex.Lock()
	for _, fault := range faults {
		fault.Times = -1
		injected = append(injected, &injectedFault{Fault: fault})
	}
	server.faults = append(server.faults, injected...)
	server.mutex.Unlock()
	return func() {
		server.mutex.Lock()
		defer server.mutex.Unlock()
		for _, fault := range injected {
			fault.Times = 0
		}
	}
}

// setTexts replaces the title and the body of target, each unless it is nil,
// as one update of an Issue through the REST API, and emits one edited with
// what changed. An update that changes neither emits nothing. Callers hold
// the mutex.
func (server *Server) setTexts(actor *account, target *item, title, body *string) {
	changes := map[string]any{}
	if title != nil && *title != target.title {
		changes["title"] = map[string]any{"from": target.title}
		target.title = *title
	}
	if body != nil && *body != target.body {
		changes["body"] = map[string]any{"from": target.body}
		target.body = *body
	}
	if len(changes) != 0 {
		server.emitItem(target, "edited", actor, map[string]any{"changes": changes})
	}
}
