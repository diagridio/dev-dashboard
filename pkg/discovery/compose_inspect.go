package discovery

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	labelComposeProject     = "com.docker.compose.project"
	labelComposeService     = "com.docker.compose.service"
	labelComposeConfigFiles = "com.docker.compose.project.config_files"
	labelComposeWorkingDir  = "com.docker.compose.project.working_dir"
)

// composeContainer is the parsed subset of `docker inspect` for one
// compose-managed container.
type composeContainer struct {
	ID        string
	Name      string
	Image     string
	Project   string
	Service   string
	Labels    map[string]string // Labels is the full container label map (compose, testcontainers, …).
	Running   bool
	StartedAt time.Time
	Argv      []string          // entrypoint + cmd
	Ports     map[int]int       // container tcp port -> published host port
	Mounts    map[string]string // container destination -> host source (bind only)

	NetworkMode string   // raw HostConfig.NetworkMode, e.g. "container:<id>", "bridge"
	Aliases     []string // network aliases and DNS names across all networks, deduplicated

	Env         []string // Config.Env — carries base-image markers like DOTNET_VERSION
	ConfigFiles string   // host path(s) of the compose file(s), comma-separated
	WorkingDir  string   // host project dir; base for relative build contexts
}

// rawComposeContainer mirrors the subset of `<runtime> inspect` we consume.
type rawComposeContainer struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	State struct {
		Status    string `json:"Status"`
		StartedAt string `json:"StartedAt"`
	} `json:"State"`
	Config struct {
		Image      string            `json:"Image"`
		Labels     map[string]string `json:"Labels"`
		Entrypoint []string          `json:"Entrypoint"`
		Cmd        []string          `json:"Cmd"`
		Env        []string          `json:"Env"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
		Networks map[string]struct {
			Aliases  []string `json:"Aliases"`
			DNSNames []string `json:"DNSNames"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
	Mounts []struct {
		Type        string `json:"Type"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
}

// parseInspectContainers decodes a batched inspect array, keeping every
// container. Project/Service are populated from compose labels when present.
func parseInspectContainers(data []byte) ([]composeContainer, error) {
	var raw []rawComposeContainer
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := make([]composeContainer, 0, len(raw))
	for _, r := range raw {
		c := composeContainer{
			ID:      r.ID,
			Name:    strings.TrimPrefix(r.Name, "/"),
			Image:   r.Config.Image,
			Project: r.Config.Labels[labelComposeProject],
			Service: r.Config.Labels[labelComposeService],
			Labels:  r.Config.Labels,
			Running: r.State.Status == "running",
			Argv:    append(append([]string{}, r.Config.Entrypoint...), r.Config.Cmd...),
			Ports:   map[int]int{},
			Mounts:  map[string]string{},

			NetworkMode: r.HostConfig.NetworkMode,
			Env:         r.Config.Env,
			ConfigFiles: r.Config.Labels[labelComposeConfigFiles],
			WorkingDir:  r.Config.Labels[labelComposeWorkingDir],
		}
		c.StartedAt, _ = time.Parse(time.RFC3339Nano, r.State.StartedAt)
		for spec, bindings := range r.NetworkSettings.Ports {
			proto := strings.SplitN(spec, "/", 2)
			if len(proto) != 2 || proto[1] != "tcp" || len(bindings) == 0 {
				continue
			}
			cp, err1 := strconv.Atoi(proto[0])
			hp, err2 := strconv.Atoi(bindings[0].HostPort)
			if err1 != nil || err2 != nil {
				continue
			}
			c.Ports[cp] = hp
		}
		netNames := make([]string, 0, len(r.NetworkSettings.Networks))
		for n := range r.NetworkSettings.Networks {
			netNames = append(netNames, n)
		}
		sort.Strings(netNames)
		seen := map[string]bool{}
		for _, n := range netNames {
			net := r.NetworkSettings.Networks[n]
			for _, a := range append(append([]string{}, net.Aliases...), net.DNSNames...) {
				if a != "" && !seen[a] {
					seen[a] = true
					c.Aliases = append(c.Aliases, a)
				}
			}
		}
		for _, m := range r.Mounts {
			if m.Type == "bind" {
				c.Mounts[m.Destination] = m.Source
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// parseComposeContainers decodes a batched inspect array, keeping only
// compose-labelled containers.
func parseComposeContainers(data []byte) ([]composeContainer, error) {
	all, err := parseInspectContainers(data)
	if err != nil {
		return nil, err
	}
	out := make([]composeContainer, 0, len(all))
	for _, c := range all {
		if c.Project == "" {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// TranslateMountPath maps a container-internal path to its host path via a
// bind-mount table (exact destination match or destination-prefix match).
// Container paths are always slash-separated (Linux containers).
func TranslateMountPath(mounts map[string]string, containerPath string) (string, bool) {
	p := strings.TrimSuffix(containerPath, "/")
	for dest, src := range mounts {
		d := strings.TrimSuffix(dest, "/")
		if p == d {
			return src, true
		}
		if strings.HasPrefix(p, d+"/") {
			return filepath.Join(src, filepath.FromSlash(strings.TrimPrefix(p, d+"/"))), true
		}
	}
	return "", false
}
