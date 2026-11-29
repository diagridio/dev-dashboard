package discovery

import (
	"os"
	"time"

	"github.com/dapr/cli/pkg/standalone"
)

// createdLayout is the time format used by the Dapr CLI in ListOutput.Created.
const createdLayout = "2006-01-02 15:04.05"

// StandaloneScanner returns a Scanner that reads running Dapr sidecars from
// the local process table via the Dapr CLI standalone.List function.
func StandaloneScanner() Scanner {
	home, _ := os.UserHomeDir()
	return newStandaloneScanner(standalone.List, gopsutilDaprdConfig, gopsutilDaprdArgs, home)
}

// newStandaloneScanner builds the standalone Scanner from its process readers:
// list (the Dapr CLI's process-table scan), daprdConfig (the --config file of
// a daprd PID, "" when unknown) and daprdArgs (a daprd PID's argv and cwd, ok
// false when it can't be read). home is the user's home dir, for daprd's
// default resources path. Injectable for tests.
func newStandaloneScanner(list func() ([]standalone.ListOutput, error), daprdConfig func(pid int) string, daprdArgs func(pid int) (args []string, cwd string, ok bool), home string) Scanner {
	return func() ([]ScanResult, error) {
		outputs, err := list()
		if err != nil {
			return nil, err
		}
		results := make([]ScanResult, 0, len(outputs))
		for _, o := range outputs {
			created, _ := time.ParseInLocation(createdLayout, o.Created, time.Local)
			results = append(results, ScanResult{
				AppID:              o.AppID,
				HTTPPort:           o.HTTPPort,
				GRPCPort:           o.GRPCPort,
				AppPort:            o.AppPort,
				DaprdPID:           o.DaprdPID,
				CLIPID:             o.CliPID,
				Created:            created,
				RunTemplate:        o.RunTemplateName,
				ResourcePaths:      o.ResourcePaths,
				DaprdResourcePaths: daprdResourcePaths(o, daprdArgs, home),
				ConfigPath:         daprdConfig(o.DaprdPID),
				Command:            o.Command,
				Source:             SourceStandalone,
				SidecarReachable:   true,
			})
		}
		return results, nil
	}
}

// daprdResourcePaths returns the resources paths a standalone daprd loads,
// for actor store matching only. The Dapr CLI fills ResourcePaths only from
// --resources-path, so a plain `dapr run` (daprd gets --components-path
// ~/.dapr/components) reports none. Then the paths come from daprd's own
// command line. nil when the CLI reports paths or daprd can't be read.
func daprdResourcePaths(o standalone.ListOutput, daprdArgs func(pid int) ([]string, string, bool), home string) []string {
	if len(o.ResourcePaths) > 0 {
		return nil
	}
	args, cwd, ok := daprdArgs(o.DaprdPID)
	if !ok {
		return nil
	}
	return resourcePathsFromArgs(args, cwd, home)
}
