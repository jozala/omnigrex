package piresources_test

import (
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
)

// The extension shows an agent a refusal of the gateway up to the length that the
// gateway's capabilities keep (decision 0114).
func TestTheExtensionShowsRefusalsUpToTheLengthOfTheGateway(t *testing.T) {
	source, err := os.ReadFile("mcp-extension.mjs")
	if err != nil {
		t.Fatal(err)
	}
	limit := regexp.MustCompile(`(?m)^const refusalLimit = (\d+);$`).FindSubmatch(source)
	if limit == nil || string(limit[1]) != strconv.Itoa(mcp.MaxToolMessageLength) {
		t.Errorf("the extension declares the limit %q, want const refusalLimit = %d;", limit, mcp.MaxToolMessageLength)
	}
}
