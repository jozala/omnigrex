package agentprofile_test

import (
	"bytes"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"testing"
)

func TestProfileStepBudgetSnapshots(t *testing.T) {
	base := []byte("---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: openai/test\npermissions:\n  read: allow\n---\nInstructions\n")
	for field, want := range map[string]string{"": "", "max_steps: unlimited\n": "unlimited", "max_steps: 1\n": "1", "max_steps: 2147483647\n": "2147483647"} {
		content := bytes.Replace(base, []byte("name:"), []byte(field+"name:"), 1)
		p, err := agentprofile.Parse(".omnigrex/team/developer.md", content, role.BuiltinPolicyCatalog())
		if err != nil {
			t.Fatal(err)
		}
		if limit := p.MaxSteps(); (limit == nil) != (want == "") || limit != nil && limit.String() != want {
			t.Fatalf("MaxSteps() of %q = %v, want %q (none when omitted)", field, limit, want)
		}
		// The snapshot is the Profile's own: changing the returned limit
		// changes nothing.
		if limit := p.MaxSteps(); limit != nil {
			*limit = stepbudget.Limit{}
			if p.MaxSteps().String() != want {
				t.Fatalf("MaxSteps() of %q exposed mutable Profile state", field)
			}
		}
	}
	for _, v := range []string{"0", "-1", "1.5", "null", "", "unknown", "2147483648", "'100'"} {
		if _, err := agentprofile.Parse(".omnigrex/team/developer.md", bytes.Replace(base, []byte("name:"), []byte("max_steps: "+v+"\nname:"), 1), role.BuiltinPolicyCatalog()); err == nil {
			t.Fatalf("accepted %q", v)
		}
	}
}
