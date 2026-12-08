package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

// productionCapabilities is the production MCP tool set over the GitHub
// capability provider: the GitHub group and complete_stage, through which
// every Turn of the configurable coordinator declares its Stage outcome.
// The built-in Role Policy grants no tool outside it.
func productionCapabilities(github *mcpgithub.Provider) ([]mcp.Capability, error) {
	stage, err := completestage.New(github)
	if err != nil {
		return nil, err
	}
	return append(github.Capabilities(), stage), nil
}

// appIdentities reads the GitHub App that an App JWT authenticates.
type appIdentities interface {
	GetAuthenticatedApp(ctx context.Context, appJWT string) (githubapi.AuthenticatedApp, error)
}

// appLogin resolves the bot login of one Omnigrex App from that App's own
// identity on GitHub, the only source of an operator-named App's slug. It
// resolves when the coordinator first needs it rather than at startup, so
// startup does not depend on GitHub, and keeps the login once resolved.
type appLogin struct {
	api    appIdentities
	signer githubapi.AppJWTProvider

	mutex sync.Mutex
	login string
}

func (app *appLogin) resolve(ctx context.Context) (string, error) {
	app.mutex.Lock()
	defer app.mutex.Unlock()
	if app.login != "" {
		return app.login, nil
	}
	jwt, err := app.signer.AppJWT(ctx)
	if err != nil {
		return "", err
	}
	authenticated, err := app.api.GetAuthenticatedApp(ctx, jwt)
	if err != nil {
		return "", fmt.Errorf("read the authenticated GitHub App: %w", err)
	}
	if strings.TrimSpace(authenticated.Slug) == "" {
		return "", fmt.Errorf("GitHub App %d has no slug", authenticated.ID)
	}
	app.login = authenticated.Slug + "[bot]"
	return app.login, nil
}

// appLogins are the bot logins of every Omnigrex App, whose events never
// trigger.
type appLogins []*appLogin

func (apps appLogins) resolve(ctx context.Context) ([]string, error) {
	logins := make([]string, 0, len(apps))
	for _, app := range apps {
		login, err := app.resolve(ctx)
		if err != nil {
			return nil, err
		}
		logins = append(logins, login)
	}
	return logins, nil
}

// consumeResults runs a result consumer or the effect worker until ctx
// ends: it consumes the next published result or due effect at once, waits
// idle when none is pending, and reports a failed consumption to onError
// and retries after retryDelay.
func consumeResults(consume func(context.Context) (bool, error), idle, retryDelay time.Duration, onError func(error)) func(context.Context) error {
	return func(ctx context.Context) error {
		for {
			consumed, err := consume(ctx)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			wait := time.Duration(0)
			switch {
			case err != nil:
				onError(err)
				wait = retryDelay
			case !consumed:
				wait = idle
			}
			if wait == 0 {
				continue
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
}
