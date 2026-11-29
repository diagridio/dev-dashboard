//go:build unit

package discovery

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/dapr/cli/pkg/standalone"
	"github.com/stretchr/testify/require"
)

func TestStandaloneScannerReadsConfigPerDaprd(t *testing.T) {
	list := func() ([]standalone.ListOutput, error) {
		return []standalone.ListOutput{
			{AppID: "a", DaprdPID: 42},
			{AppID: "b", DaprdPID: 43},
		}, nil
	}
	var called []int
	config := func(pid int) string {
		called = append(called, pid)
		if pid == 42 {
			return "/proj/a.yaml"
		}
		return ""
	}

	results, err := newStandaloneScanner(list, config, noArgs, "/home/u")()
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, "/proj/a.yaml", results[0].ConfigPath)
	require.Empty(t, results[1].ConfigPath)
	require.Equal(t, []int{42, 43}, called)
}

func TestStandaloneScannerListError(t *testing.T) {
	boom := errors.New("boom")
	list := func() ([]standalone.ListOutput, error) { return nil, boom }
	config := func(int) string {
		t.Fatal("daprdConfig must not be called when listing fails")
		return ""
	}

	_, err := newStandaloneScanner(list, config, noArgs, "/home/u")()
	require.ErrorIs(t, err, boom)
}

func noArgs(int) ([]string, string, bool) { return nil, "", false }

// TestStandaloneScannerDaprdResourcePaths: the Dapr CLI fills ResourcePaths
// only from --resources-path, so a plain `dapr run` (daprd gets
// --components-path ~/.dapr/components) reports none. ResourcePaths stays as
// the CLI reports it (the store election reads it); DaprdResourcePaths gets
// daprd's own args, or daprd's default ~/.dapr/components when it has neither.
func TestStandaloneScannerDaprdResourcePaths(t *testing.T) {
	home := filepath.FromSlash("/home/u")
	cases := []struct {
		name    string
		cli     []string
		args    []string
		cwd     string
		ok      bool
		want    []string
		noReads bool
	}{
		{name: "components-path", args: []string{"daprd", "--app-id", "x", "--components-path", "/x"}, ok: true, want: []string{"/x"}},
		{name: "repeated resources-path", args: []string{"daprd", "--resources-path", "/a", "--resources-path", "/b"}, ok: true, want: []string{"/a", "/b"}},
		{name: "equals form", args: []string{"daprd", "--resources-path=/a", "-components-path=/b"}, ok: true, want: []string{"/a", "/b"}},
		{name: "relative resolved against cwd", args: []string{"daprd", "--resources-path", "./res"}, cwd: "/proj", ok: true, want: []string{"/proj/res"}},
		{name: "relative without cwd is dropped", args: []string{"daprd", "--resources-path", "./res"}, ok: true, want: nil},
		{name: "no flags uses daprd default", args: []string{"daprd", "--app-id", "x"}, ok: true, want: []string{filepath.Join(home, ".dapr", "components")}},
		{name: "unreadable daprd stays empty", ok: false, want: nil},
		{name: "cli value set", cli: []string{"/cli/res"}, args: []string{"daprd", "--components-path", "/x"}, ok: true, want: nil, noReads: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			list := func() ([]standalone.ListOutput, error) {
				return []standalone.ListOutput{{AppID: "a", DaprdPID: 42, ResourcePaths: tc.cli}}, nil
			}
			reads := 0
			args := func(pid int) ([]string, string, bool) {
				reads++
				require.Equal(t, 42, pid)
				return tc.args, tc.cwd, tc.ok
			}
			results, err := newStandaloneScanner(list, func(int) string { return "" }, args, home)()
			require.NoError(t, err)
			require.Len(t, results, 1)
			want := tc.want
			for i := range want {
				want[i] = filepath.FromSlash(want[i])
			}
			require.Equal(t, tc.cli, results[0].ResourcePaths, "ResourcePaths must stay as the CLI reports it")
			require.Equal(t, want, results[0].DaprdResourcePaths)
			if tc.noReads {
				require.Zero(t, reads, "daprd args must not be read when the CLI reports resource paths")
			}
		})
	}
}
