package coordinator

import "github.com/jozala/omnigrex/internal/runtime/agentevent"

// AgentEvents takes what the execution platform observes of the running Turns
// (M9 slice U6), from which people see what each agent does. It never fails, since
// its error would end the Turn.
func (coordinator *Coordinator) AgentEvents() agentevent.Sink { return agentevent.NoopSink{} }
