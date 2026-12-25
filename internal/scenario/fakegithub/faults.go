package fakegithub

import (
	"bytes"
	"net/http"
	"slices"
)

// Fault makes REST calls of the Omnigrex Apps fail as GitHub's transient
// errors and lost responses do, so a scenario can prove that a client
// retries and that its retries are idempotent. A call matches when its
// method is Method, its request path is Path, and its JSON body contains
// Body; a fault without a Method or a Path matches every one. The fake answers the next Times matching calls with Status, and
// every matching call when Times is negative: before it applies the call,
// so GitHub's state, the mutation log, and the webhooks stay unchanged, or,
// with AfterApply, after it applied the call, as a response lost after a
// mutation that happened. A fault with an Actor matches only the calls of
// the App whose bot login it names, so a scenario can tell which App's
// credential a call used. Message is the error message of the answer, as
// GitHub's JSON error body carries it; without one the fake names the
// injected fault. A Truncated fault answers 200 with a JSON body cut
// short, as a connection reset during the response leaves it, instead of
// an error status.
type Fault struct {
	Method, Path, Body string
	Actor              string
	Status             int
	Message            string
	AfterApply         bool
	Truncated          bool
	Times              int
}

type injectedFault struct {
	Fault
	hits int
}

// InjectFault adds fault behind the faults injected before it and returns
// how many calls it has failed so far. A call matches at most one fault, the
// first matching one with failures left.
func (server *Server) InjectFault(fault Fault) (hits func() int) {
	if fault.Truncated != (fault.Status == 0) || !fault.Truncated && fault.Status < http.StatusBadRequest {
		panic("fakegithub: a fault answers an HTTP error status, or is truncated without one")
	}
	injected := &injectedFault{Fault: fault}
	server.mutex.Lock()
	server.faults = append(server.faults, injected)
	server.mutex.Unlock()
	return func() int {
		server.mutex.Lock()
		defer server.mutex.Unlock()
		return injected.hits
	}
}

// callHook is a function that runs before a REST call is served.
type callHook struct {
	method, path string
	run          func()
}

// BeforeCall runs hook once, outside the server's lock, before the next
// REST call with method on path is served, so a scenario can act while the
// target waits on GitHub, such as to deliver a webhook between two calls of
// one operation.
func (server *Server) BeforeCall(method, path string, hook func()) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.hooks = append(server.hooks, callHook{method: method, path: path, run: hook})
}

// takeHook removes and returns the first hook for method on path, or nil.
func (server *Server) takeHook(method, path string) func() {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	for index, hook := range server.hooks {
		if hook.method == method && hook.path == path {
			server.hooks = slices.Delete(server.hooks, index, index+1)
			return hook.run
		}
	}
	return nil
}

// matchFault returns the fault that fails a call, counting the failure, or
// nil. The caller holds the mutex.
func (server *Server) matchFault(method, path, actor string, body []byte) *injectedFault {
	for _, fault := range server.faults {
		if fault.Method != "" && fault.Method != method || fault.Path != "" && fault.Path != path || !bytes.Contains(body, []byte(fault.Body)) || fault.Actor != "" && fault.Actor != actor {
			continue
		}
		if fault.Times >= 0 && fault.hits >= fault.Times {
			continue
		}
		fault.hits++
		return fault
	}
	return nil
}
