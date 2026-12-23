package github

import (
	"context"
	"errors"
	"sync"
	"time"
)

const InstallationTokenRefreshWindow = time.Minute
const InstallationTokenRefreshTimeout = 30 * time.Second

var (
	ErrInvalidInstallationID    = errors.New("GitHub App installation ID must be positive")
	ErrInvalidInstallationToken = errors.New("invalid GitHub App installation token")
)

type InstallationToken struct {
	Token       string                  `json:"token"`
	ExpiresAt   time.Time               `json:"expires_at"`
	Permissions InstallationPermissions `json:"permissions"`
}

type InstallationPermissions map[string]string

type InstallationTokenRequester interface {
	CreateInstallationToken(context.Context, string, int64, ...int64) (InstallationToken, error)
}

type InstallationTokenCache struct {
	provider  AppJWTProvider
	requester InstallationTokenRequester
	clock     Clock

	mutex   sync.Mutex
	tokens  map[tokenScope]InstallationToken
	flights map[tokenScope]*installationTokenFlight
}

// tokenScope is what a token reaches: one repository of an installation, or all
// of them when repository is 0.
type tokenScope struct{ installation, repository int64 }

type installationTokenFlight struct {
	done  chan struct{}
	token string
	err   error
}

func NewInstallationTokenCache(provider AppJWTProvider, requester InstallationTokenRequester, clock Clock) *InstallationTokenCache {
	if clock == nil {
		clock = systemClock{}
	}
	return &InstallationTokenCache{
		provider:  provider,
		requester: requester,
		clock:     clock,
		tokens:    make(map[tokenScope]InstallationToken),
		flights:   make(map[tokenScope]*installationTokenFlight),
	}
}

// Token returns a token for every repository of the installation.
func (cache *InstallationTokenCache) Token(ctx context.Context, installationID int64) (string, error) {
	return cache.RepositoryToken(ctx, installationID, 0)
}

// RepositoryToken returns a token that is limited to the repository with
// repositoryID, or for every one of the installation when that is 0.
func (cache *InstallationTokenCache) RepositoryToken(ctx context.Context, installationID, repositoryID int64) (string, error) {
	scope := tokenScope{installation: installationID, repository: repositoryID}
	if installationID <= 0 {
		return "", &ConfigurationError{Cause: ErrInvalidInstallationID}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	cache.mutex.Lock()
	if token, ok := cache.tokens[scope]; ok && cache.clock.Now().Add(InstallationTokenRefreshWindow).Before(token.ExpiresAt) {
		cache.mutex.Unlock()
		return token.Token, nil
	}
	flight := cache.flights[scope]
	if flight == nil {
		flight = &installationTokenFlight{done: make(chan struct{})}
		cache.flights[scope] = flight
		go cache.refresh(ctx, scope, flight)
	}
	cache.mutex.Unlock()

	select {
	case <-flight.done:
		return flight.token, flight.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (cache *InstallationTokenCache) refresh(ctx context.Context, scope tokenScope, flight *installationTokenFlight) {
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), InstallationTokenRefreshTimeout)
	defer cancel()
	jwt, err := cache.provider.AppJWT(refreshCtx)
	var repositoryIDs []int64
	if scope.repository != 0 {
		repositoryIDs = []int64{scope.repository}
	}
	var token InstallationToken
	if err == nil {
		token, err = cache.requester.CreateInstallationToken(refreshCtx, jwt, scope.installation, repositoryIDs...)
	}
	if err == nil && (token.Token == "" || !cache.clock.Now().Add(InstallationTokenRefreshWindow).Before(token.ExpiresAt)) {
		err = ErrInvalidInstallationToken
	}

	cache.mutex.Lock()
	if err == nil {
		cache.tokens[scope] = token
		flight.token = token.Token
	}
	flight.err = err
	delete(cache.flights, scope)
	close(flight.done)
	cache.mutex.Unlock()
}
