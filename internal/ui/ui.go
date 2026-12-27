// Package ui serves the REST API of api/openapi.yaml and the Omnigrex UI to
// the people that an authentication proxy signs in (decision 0111).
package ui

import (
	"context"
	_ "embed"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/server"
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
	// URL is the address at which people open the UI (OMNIGREX_UI_URL), or "".
	// The single-user mode, which has no proxy in front of it, accepts its host.
	URL string
	// Application is the built application, with its index.html at the root,
	// or nil when the binary was built without it.
	Application fs.FS
	// Logger receives why a request failed, or nil for nowhere. Nothing that
	// it gets names a person.
	Logger *slog.Logger
}

type handler struct {
	coordinator *coordinator.Coordinator
	identity    Identity
	logger      *slog.Logger
}

// NewHandler returns the handler of the UI's listener. In the single-user mode it
// refuses a request to another host first. It then refuses a write from another
// origin, then a request that names no person, and serves every other one with
// the record of its person (UI-Q19).
func NewHandler(config Config) http.Handler {
	handler := handler{coordinator: config.Coordinator, identity: config.Identity, logger: config.Logger}
	if handler.logger == nil {
		handler.logger = slog.New(slog.DiscardHandler)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", handler.me)
	mux.HandleFunc("GET /api/repositories", handler.repositories)
	mux.HandleFunc("GET /api/workflows", handler.workflows)
	mux.HandleFunc("GET /api/work-items", handler.workItems)
	mux.HandleFunc("POST /api/work-items", handler.createWorkItem)
	mux.HandleFunc("GET /api/inbox", handler.inbox)
	mux.HandleFunc("GET /api/work-items/{reference}", handler.workItemPage)
	mux.HandleFunc("GET /api/work-items/{reference}/plan-revisions/{revision}", handler.planRevision)
	mux.HandleFunc("POST /api/work-items/{reference}/texts", handler.editTexts)
	mux.HandleFunc("GET /api/work-items/{reference}/workflows", handler.workflowStarts)
	mux.HandleFunc("POST /api/work-items/{reference}/start", handler.startWorkflow)
	mux.HandleFunc("POST /api/work-items/{reference}/mirror", handler.createMirror)
	mux.HandleFunc("POST /api/work-items/{reference}/mirror/link", handler.linkMirror)
	mux.HandleFunc("POST /api/work-items/{reference}/comments", handler.comment)
	mux.HandleFunc("POST /api/work-items/{reference}/answers", handler.answerRound)
	mux.HandleFunc("POST /api/work-items/{reference}/amendments", handler.amend)
	mux.HandleFunc("POST /api/work-items/{reference}/steering", handler.steer)
	mux.HandleFunc("GET /api/work-items/{reference}/actions", handler.actions)
	mux.HandleFunc("POST /api/work-items/{reference}/actions/{action}", handler.runAction)
	mux.HandleFunc("POST /api/work-items/{reference}/resume", handler.resume)
	mux.HandleFunc("POST /api/work-items/{reference}/close", handler.closeWorkItem)
	mux.HandleFunc("POST /api/work-items/{reference}/reopen", handler.reopen)
	mux.HandleFunc("POST /api/work-items/{reference}/reviews", handler.submitReview)
	mux.HandleFunc("GET /api/events", handler.events)
	mux.HandleFunc("GET /api/usage", handler.usage)
	mux.HandleFunc("GET /api/", func(response http.ResponseWriter, _ *http.Request) {
		refuse(response, http.StatusNotFound, "The API has no such path.")
	})
	mux.Handle("GET /", serveApplication(config.Application))
	origins := http.NewCrossOriginProtection()
	origins.SetDenyHandler(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		refuse(response, http.StatusForbidden, "Omnigrex accepts no write from another origin.")
	}))
	served := origins.Handler(finishWrites(handler.withPerson(mux)))
	if config.Identity.SingleUser != "" {
		served = ownHostOnly(config.URL, served)
	}
	return withHeaders(served)
}

// contentSecurityPolicy is a file so that the browser suite of the application
// runs under the same policy (ui/vite.config.ts).
//
//go:embed content-security-policy.txt
var contentSecurityPolicy string

// withHeaders sets the headers that every answer has. The application loads
// nothing from elsewhere, and no other site shows it in a frame, in which a
// person could act without knowing.
func withHeaders(next http.Handler) http.Handler {
	policy := strings.TrimSpace(contentSecurityPolicy)
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		header := response.Header()
		header.Set("Content-Security-Policy", policy)
		header.Set("Referrer-Policy", "same-origin")
		header.Set("X-Content-Type-Options", "nosniff")
		if isAPI(request) {
			header.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(response, request)
	})
}

func isAPI(request *http.Request) bool { return strings.HasPrefix(request.URL.Path, "/api/") }

// deny refuses request with reason, in the form of what it asks for.
func deny(response http.ResponseWriter, request *http.Request, status int, reason string) {
	if isAPI(request) {
		refuse(response, status, reason)
		return
	}
	http.Error(response, reason, status)
}

// writeLimit bounds a write, which does not end when its person leaves: a wait for the
// database has no limit of its own. It leaves room for two whole tries of an effect.
const writeLimit = 2 * time.Minute

// finishWrites serves a write to its end, also when the person leaves the page before
// the answer, since what they sent counts all the same. Nothing waits for a read then.
func finishWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet || request.Method == http.MethodHead {
			next.ServeHTTP(response, request)
			return
		}
		ctx, end := server.WithoutClient(request.Context())
		defer end()
		ctx, cancel := context.WithTimeout(ctx, writeLimit)
		defer cancel()
		next.ServeHTTP(response, request.WithContext(ctx))
	})
}

type personKey struct{}

// withPerson serves a request with the record of the person who makes it, and
// refuses one that names nobody.
func (handler handler) withPerson(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		id, name, email := handler.identity.of(request)
		if id == "" {
			deny(response, request, http.StatusUnauthorized, "This request names no person. Open Omnigrex through its authentication proxy.")
			return
		}
		user, err := handler.coordinator.SeeUser(request.Context(), id, name, email)
		if err != nil {
			handler.logFailed(request, "record the person of a UI request", err)
			deny(response, request, http.StatusInternalServerError, "Omnigrex could not read who you are. Try again.")
			return
		}
		next.ServeHTTP(response, request.WithContext(context.WithValue(request.Context(), personKey{}, user)))
	})
}

// of names the person of request: by their user, or "" when it names nobody,
// their name, which is the user without another, and their email address, if
// any. A user header that comes more than once names nobody, since it does not
// say which of them the proxy set.
func (identity Identity) of(request *http.Request) (user, name, email string) {
	if identity.SingleUser != "" {
		return identity.SingleUser, identity.SingleUser, ""
	}
	users := request.Header.Values(identity.UserHeader)
	if len(users) != 1 || !utf8.ValidString(users[0]) {
		return "", "", ""
	}
	user = strings.TrimSpace(users[0])
	name, email = headerText(request, identity.NameHeader), headerText(request, identity.EmailHeader)
	if name == "" {
		name = user
	}
	return user, name, email
}

func headerText(request *http.Request, header string) string {
	return strings.TrimSpace(strings.ToValidUTF8(request.Header.Get(header), "\uFFFD"))
}

func personOf(request *http.Request) repository.User {
	user, _ := request.Context().Value(personKey{}).(repository.User)
	return user
}
