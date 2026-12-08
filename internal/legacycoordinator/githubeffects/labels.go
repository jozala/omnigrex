package githubeffects

import (
	"errors"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

func labelPresent(labels []githubapi.Label, name string) bool {
	for _, label := range labels {
		if label.Name == name {
			return true
		}
	}
	return false
}

func isAPIStatus(err error, status int) bool {
	var apiError *githubapi.APIError
	return errors.As(err, &apiError) && apiError.StatusCode == status
}
