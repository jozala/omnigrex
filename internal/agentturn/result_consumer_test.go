package agentturn_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestNewResultConsumerValidatesDependenciesAndTiming(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	valid := agentturn.ResultConsumerConfig{
		ClaimOwner: "result-consumer", LeaseDuration: time.Minute, HeartbeatInterval: time.Second,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	}
	dependencies := agentturn.ResultConsumerDependencies{Store: fixture.store, Outcomes: fixture.outcomes}
	if _, err := agentturn.NewResultConsumer(dependencies, valid); err != nil {
		t.Fatalf("NewResultConsumer() with a valid configuration error = %v", err)
	}
	for name, test := range map[string]struct {
		dependencies agentturn.ResultConsumerDependencies
		update       func(*agentturn.ResultConsumerConfig)
	}{
		"missing store":          {dependencies: agentturn.ResultConsumerDependencies{Outcomes: fixture.outcomes}},
		"missing outcomes":       {dependencies: agentturn.ResultConsumerDependencies{Store: fixture.store}},
		"blank owner":            {dependencies: dependencies, update: func(config *agentturn.ResultConsumerConfig) { config.ClaimOwner = " " }},
		"heartbeat beyond lease": {dependencies: dependencies, update: func(config *agentturn.ResultConsumerConfig) { config.HeartbeatInterval = config.LeaseDuration }},
		"missing retry delay":    {dependencies: dependencies, update: func(config *agentturn.ResultConsumerConfig) { config.RetryDelay = 0 }},
		"missing idle poll":      {dependencies: dependencies, update: func(config *agentturn.ResultConsumerConfig) { config.IdlePollInterval = 0 }},
	} {
		config := valid
		if test.update != nil {
			test.update(&config)
		}
		if _, err := agentturn.NewResultConsumer(test.dependencies, config); !errors.Is(err, agentturn.ErrInvalidResultConsumer) {
			t.Errorf("%s: NewResultConsumer() error = %v, want ErrInvalidResultConsumer", name, err)
		}
	}
}
