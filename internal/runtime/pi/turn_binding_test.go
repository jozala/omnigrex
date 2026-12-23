package pi_test

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/pi"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
)

// The Pi adapter configures only executions bound to its own Runtime Profile.
func TestTurnAdapterRejectsAnotherRuntimeProfileBinding(t *testing.T) {
	for name, rebind := range map[string]func(*turnlaunch.Preparation){
		"name":    func(preparation *turnlaunch.Preparation) { preparation.Key.RuntimeProfileName = "other-rpc" },
		"version": func(preparation *turnlaunch.Preparation) { preparation.Key.RuntimeProfileVersion = "v3" },
	} {
		t.Run(name, func(t *testing.T) {
			client, runtime := net.Pipe()
			t.Cleanup(func() { _ = client.Close(); _ = runtime.Close() })
			go func() { _, _ = io.Copy(io.Discard, runtime) }()
			preparation := checkedInputsPreparation(t, client, turnlaunch.Inputs{
				Selection: agent.ModelSelection{Model: "openai/o4-mini", Thinking: "off"}, Instructions: "CHECKED_CURRENT_DEPLOYMENT_GUIDANCE",
				MCPTools: []string{"get_work_item", "submit_review"},
			})
			rebind(&preparation)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if connect, err := (pi.TurnAdapter{StartupTimeout: time.Second}).Configure(ctx, preparation); connect != nil || !errors.Is(err, pi.ErrConfiguration) {
				t.Fatalf("Configure() error = %v, want ErrConfiguration without a connector", err)
			}
		})
	}
}
