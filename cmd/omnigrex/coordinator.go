package main

import (
	"context"
	"fmt"
	"slices"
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

// appLogins resolves the bot logins of the Omnigrex Apps from GitHub, the
// only source of an operator-named App's slug. It resolves when a binding
// first needs them rather than at startup, so startup does not depend on
// GitHub, and keeps the logins once every App resolved.
type appLogins struct {
	api interface {
		GetAuthenticatedApp(ctx context.Context, appJWT string) (githubapi.AuthenticatedApp, error)
	}
	signers []githubapi.AppJWTProvider

	mutex  sync.Mutex
	logins []string
}

func (apps *appLogins) resolve(ctx context.Context) ([]string, error) {
	apps.mutex.Lock()
	defer apps.mutex.Unlock()
	if apps.logins != nil {
		return slices.Clone(apps.logins), nil
	}
	logins := make([]string, 0, len(apps.signers))
	for _, signer := range apps.signers {
		jwt, err := signer.AppJWT(ctx)
		if err != nil {
			return nil, err
		}
		app, err := apps.api.GetAuthenticatedApp(ctx, jwt)
		if err != nil {
			return nil, fmt.Errorf("read the authenticated GitHub App: %w", err)
		}
		if strings.TrimSpace(app.Slug) == "" {
			return nil, fmt.Errorf("GitHub App %d has no slug", app.ID)
		}
		logins = append(logins, app.Slug+"[bot]")
	}
	apps.logins = logins
	return slices.Clone(logins), nil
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
