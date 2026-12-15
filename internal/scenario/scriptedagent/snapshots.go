package scriptedagent

import (
	"context"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// AcquireSnapshot is the snapshot acquirer of a scripted Turn's
// refresh_default_branch (mcpgithub.SnapshotAcquirer): a scripted workspace
// holds no Git objects, so the snapshot only names the observed commit and
// the ref it would be fetched to.
func (agent *Agent) AcquireSnapshot(_ context.Context, _, _, sha, ref string) (execution.GitSnapshot, error) {
	return execution.GitSnapshot{SHA: sha, Ref: ref}, nil
}

// InstallSnapshot installs a refreshed default-branch snapshot in a
// scripted Turn's workspace (execution.SnapshotInstaller): under the
// execution's fence it records the commit as the Turn's latest refresh
// (Refreshes) and installs nothing else.
func (agent *Agent) InstallSnapshot(ctx context.Context, _ execution.WorkspaceRef, snapshot execution.GitSnapshot, fence execution.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error {
		agent.mutex.Lock()
		defer agent.mutex.Unlock()
		agent.refreshes = append(agent.refreshes, snapshot.SHA)
		return nil
	})
}

// Refreshes returns the default-branch commits that scripted Turns'
// refresh_default_branch calls installed, in order.
func (agent *Agent) Refreshes() []string {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return append([]string(nil), agent.refreshes...)
}
