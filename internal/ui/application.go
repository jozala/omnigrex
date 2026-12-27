package ui

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// embedded holds the output of the application's build in application/dist,
// when there is one, and always the page that tells how to build it, so that
// the binary compiles from the Go sources alone.
//
//go:embed all:application
var embedded embed.FS

// EmbeddedApplication is the application that the binary was built with, or nil
// when it was built without one.
func EmbeddedApplication() fs.FS {
	const directory = "application/dist"
	if _, err := fs.Stat(embedded, directory+"/index.html"); err != nil {
		return nil
	}
	application, err := fs.Sub(embedded, directory)
	if err != nil {
		return nil
	}
	return application
}

// serveApplication serves the files of application, or, without one, the page
// that tells how to build it. The build names every file under /assets/ after
// its content, so a browser keeps these and asks for the others again. The inbox,
// the usage, the page of a Work Item, and the one that creates one have paths of
// their own, at which the application starts, too. It lists no directory.
func serveApplication(application fs.FS) http.Handler {
	if application == nil {
		return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			response.Header().Set("Cache-Control", "no-cache")
			http.ServeFileFS(response, request, embedded, "application/unbuilt.html")
		})
	}
	files := http.FileServerFS(application)
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/" && strings.HasSuffix(request.URL.Path, "/") {
			http.NotFound(response, request)
			return
		}
		if strings.HasPrefix(request.URL.Path, "/assets/") {
			response.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			response.Header().Set("Cache-Control", "no-cache")
		}
		if startsApplication(request.URL.Path) {
			http.ServeFileFS(response, request, application, "index.html")
			return
		}
		files.ServeHTTP(response, request)
	})
}

// startsApplication reports whether the page at path is one of the application
// other than the overview at the root.
func startsApplication(path string) bool {
	if reference, page := strings.CutPrefix(path, "/work-items/"); page {
		_, valid := repository.WorkItemNumber(reference)
		return valid || reference == "new"
	}
	return path == "/inbox" || path == "/usage"
}
