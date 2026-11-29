package discovery

import (
	"path/filepath"
	"strings"

	gproc "github.com/shirou/gopsutil/v4/process"
)

// configFromArgs returns the Configuration file daprd was started with, from
// its --config flag. The Dapr CLI resolves a run template's configFilePath
// (relative to the template dir or the app's appDirPath) to an absolute path
// before launching daprd, but a plain `dapr run --config ./x.yaml` passes the
// path through, so a relative value is resolved against daprd's cwd.
// Returns "" when the flag is absent, and also when the path is relative and
// daprd's cwd is unknown: resolving it against the dashboard's own cwd would
// point at the wrong file.
func configFromArgs(args []string, cwd string) string {
	path := parseFlags(args)["config"]
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		if cwd == "" {
			return ""
		}
		path = filepath.Join(cwd, path)
	}
	return filepath.Clean(path)
}

// resourcePathsFromArgs returns every --resources-path and --components-path
// (the legacy name) value on a daprd command line, in order. It accepts the
// -flag value, --flag value and --flag=value forms, repeated. A relative path
// is resolved against daprd's cwd and dropped when the cwd is unknown, as in
// configFromArgs. With neither flag present daprd loads its default,
// ~/.dapr/components, so that is returned (nil when home is unknown).
func resourcePathsFromArgs(args []string, cwd, home string) []string {
	var paths []string
	found := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "-") {
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(tok, "-"), "=")
		if name != "resources-path" && name != "components-path" {
			continue
		}
		found = true
		if !hasValue {
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				continue
			}
			value = args[i+1]
			i++
		}
		if value == "" {
			continue
		}
		if !filepath.IsAbs(value) {
			if cwd == "" {
				continue
			}
			value = filepath.Join(cwd, value)
		}
		paths = append(paths, filepath.Clean(value))
	}
	if !found && home != "" {
		return []string{filepath.Join(home, ".dapr", "components")}
	}
	return paths
}

// gopsutilDaprdConfig reads the --config path from a running daprd's command
// line. Returns "" when the process can't be inspected or has no --config.
func gopsutilDaprdConfig(pid int) string {
	args, cwd, ok := gopsutilDaprdArgs(pid)
	if !ok {
		return ""
	}
	return configFromArgs(args, cwd)
}

// gopsutilDaprdArgs reads a running daprd's command line and working
// directory (cwd "" when unknown). ok is false when the process can't be
// inspected.
func gopsutilDaprdArgs(pid int) (args []string, cwd string, ok bool) {
	if pid <= 0 {
		return nil, "", false
	}
	p, err := gproc.NewProcess(int32(pid))
	if err != nil {
		return nil, "", false
	}
	args, err = p.CmdlineSlice()
	if err != nil {
		return nil, "", false
	}
	cwd, _ = p.Cwd()
	return args, cwd, true
}
