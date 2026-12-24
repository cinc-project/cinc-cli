package cmd

import (
	"context"
	"os"
	"testing"

	"github.com/cinc-project/cinc-cli/cli/config"
)

// TestMain keeps setup from connecting to the made-up servers most tests
// configure. A test of the check itself puts client.CheckServer back.
func TestMain(m *testing.M) {
	checkServer = func(context.Context, config.Profile) error { return nil }
	os.Exit(m.Run())
}
