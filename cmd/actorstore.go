package cmd

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/diagridio/dev-dashboard/pkg/actors"
	"github.com/diagridio/dev-dashboard/pkg/addrmap"
	"github.com/diagridio/dev-dashboard/pkg/discovery"
	"github.com/diagridio/dev-dashboard/pkg/statestore"
)

// tcSource marks a store id that names a component extracted from a
// Testcontainers daprd container. These stores feed actor store matching
// only: they are never added to the registry, the scan paths or detectAuto,
// so they can't win the workflow store election or show on the State page.
const tcSource = "tc"

// tcStoreID is the id StateFor accepts for an extracted Testcontainers
// component, keyed by its "<container>:<path>". The source prefix lets
// resolveComponent recognise it without a registry lookup.
func tcStoreID(key string) string {
	return tcSource + "-" + entryID(tcSource, key)
}

// actorFlag reports whether a component is flagged as the actor state store.
// Dapr parses the value case-insensitively.
func actorFlag(md map[string]string) bool {
	return strings.EqualFold(md["actorStateStore"], "true")
}

// ActorStoreFor answers which store holds an app's actor state.
//
// The app's own components win: a store whose component sits under the app's
// resource paths, including components extracted from its Testcontainers
// daprd container. A store set explicitly (a manual connection, the
// --statestore / DEVDASHBOARD_STATESTORE_FILE component, or a component under
// DEVDASHBOARD_RESOURCES_PATH) comes next. A
// same-named store from anywhere else is never used: reading it could show
// another store's data with no warning, so the ref carries a Hint instead.
//
// OK=false with a Name and no Hint means the app loads a state component the
// dashboard has no connection for (or none flagged actorStateStore). The
// reported name is a best guess: sidecar metadata does not carry the
// actorStateStore flag. Name empty means the app loads no state component.
func (rc *reconciler) ActorStoreFor(in discovery.Instance) actors.StoreRef {
	loaded := map[string]bool{}
	for _, c := range in.Components {
		if strings.HasPrefix(c.Type, "state.") {
			loaded[c.Name] = true
		}
	}
	if len(loaded) == 0 {
		return actors.StoreRef{}
	}

	if rc.registry == nil {
		// Container posture: no registry, so no manual connections.
		if comp, ok := rc.tcActorComponent(in, loaded); ok {
			return rc.tcActorRef(comp)
		}
		return rc.containerActorStore(loaded)
	}

	own := actorOwnPaths(in)
	entries := rc.registry.List()
	det := rc.detectRegistry(entries)
	connected := map[string]bool{}
	var explicit *actors.StoreRef
	var notOwnName string
	var notOwnPaths []string // flagged stores with a loaded name, outside the app
	for _, e := range entries {
		if e.Dismissed || !loaded[e.Name] {
			continue
		}
		connected[e.Name] = true
		comp, _ := rc.componentForEntry(e, det)
		if !actorFlag(comp.Metadata) {
			continue
		}
		switch {
		case e.Source != SourceManual && pathUnder(comp.Path, own):
			return actors.StoreRef{ID: e.ID, Name: e.Name, OK: true}
		case e.Source == SourceManual || rc.explicitFile(comp.Path):
			if explicit == nil {
				explicit = &actors.StoreRef{ID: e.ID, Name: e.Name, OK: true}
			}
		default:
			if notOwnName == "" {
				notOwnName = e.Name
			}
			if e.Name == notOwnName {
				notOwnPaths = append(notOwnPaths, comp.Path)
			}
		}
	}
	if explicit == nil {
		// Components under DEVDASHBOARD_RESOURCES_PATH that aren't registry
		// entries are explicit too.
		for _, c := range rc.resourcesPathComponents() {
			if loaded[c.Name] && actorFlag(c.Metadata) {
				explicit = &actors.StoreRef{ID: entryID(SourceAuto, normPath(c.Path)), Name: c.Name, OK: true}
				break
			}
		}
	}
	if explicit != nil {
		return *explicit
	}
	// Testcontainers: components extracted from the app's own daprd container.
	// Explicit settings above still win over them.
	if comp, ok := rc.tcActorComponent(in, loaded); ok {
		return rc.tcActorRef(comp)
	}
	if notOwnName != "" {
		return actors.StoreRef{Name: notOwnName, Hint: notOwnHint(notOwnName, notOwnPaths, own)}
	}
	return actors.StoreRef{Name: firstName(loaded, connected)}
}

// actorOwnPaths returns the paths whose components count as the app's own:
// the resource paths the Dapr CLI reports, else the ones read from a
// standalone daprd's command line (a plain `dapr run` loads
// ~/.dapr/components without the CLI reporting it).
func actorOwnPaths(in discovery.Instance) []string {
	if len(in.ResourcePaths) > 0 {
		return in.ResourcePaths
	}
	return in.DaprdResourcePaths
}

// containerActorStore matches the app's actor store without a registry
// (container posture): the elected store first, then the components mounted
// under DEVDASHBOARD_RESOURCES_PATH.
func (rc *reconciler) containerActorStore(loaded map[string]bool) actors.StoreRef {
	name := firstName(loaded, nil)
	if active := rc.activeComponent(); active != nil && loaded[active.Name] {
		if actorFlag(active.Metadata) {
			return actors.StoreRef{ID: entryID(SourceAuto, normPath(active.Path)), Name: active.Name, OK: true}
		}
		name = active.Name
	}
	for _, c := range rc.resourcesPathComponents() {
		if loaded[c.Name] && actorFlag(c.Metadata) {
			return actors.StoreRef{ID: entryID(SourceAuto, normPath(c.Path)), Name: c.Name, OK: true}
		}
	}
	looked := "DEVDASHBOARD_RESOURCES_PATH isn't set"
	if len(rc.extraResPaths) > 0 {
		looked = "looked in " + strings.Join(rc.extraResPaths, ", ")
	}
	return actors.StoreRef{Name: name, Hint: fmt.Sprintf(
		"This app's sidecar loaded the state component %q, but the dashboard has no component named %q with actorStateStore set to true (%s). "+
			"Set DEVDASHBOARD_STATESTORE_FILE to its component file, or mount it under DEVDASHBOARD_RESOURCES_PATH.",
		name, name, looked)}
}

// notOwnHint explains why a same-named store from outside the app isn't used.
func notOwnHint(name string, found, resPaths []string) string {
	where := "the app reports no resource paths"
	if len(resPaths) > 0 {
		where = "the app's resource paths: " + strings.Join(resPaths, ", ")
	}
	return fmt.Sprintf(
		"This app's sidecar loaded the state component %q, but the dashboard found it only outside the app's own resources (found %s), "+
			"and no %q under the app's resources is flagged actorStateStore (%s). "+
			"The outside one isn't used, so another store's data isn't shown here. Point --statestore or DEVDASHBOARD_STATESTORE_FILE at the app's component file.",
		name, strings.Join(found, ", "), name, where)
}

// firstName returns the alphabetically first loaded name not in skip, or the
// first loaded name when every one is in skip.
func firstName(loaded, skip map[string]bool) string {
	names := make([]string, 0, len(loaded))
	for n := range loaded {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if !skip[n] {
			return n
		}
	}
	return names[0]
}

// explicitFile reports whether compPath came from the --statestore /
// DEVDASHBOARD_STATESTORE_FILE setting or sits under DEVDASHBOARD_RESOURCES_PATH.
func (rc *reconciler) explicitFile(compPath string) bool {
	if rc.stateStorePath != "" && pathUnder(compPath, []string{rc.stateStorePath}) {
		return true
	}
	return len(rc.extraResPaths) > 0 && pathUnder(compPath, rc.extraResPaths)
}

// resourcesPathComponents detects the state components under the container
// posture's DEVDASHBOARD_RESOURCES_PATH, secrets resolved. They are matched
// for actors only and never enter the election.
func (rc *reconciler) resourcesPathComponents() []statestore.Component {
	if len(rc.extraResPaths) == 0 {
		return nil
	}
	det := detectAuto(rc.extraResPaths, slog.Default().With("component", "reconciler"))
	for i := range det.components {
		det.components[i].Metadata, _ = resolveComponentSecrets(rc.secretsSvc, det.components[i])
	}
	return det.components
}

// tcComponents parses the extracted Testcontainers files into components whose
// Path is "<container>:<path>". Empty when that scanner is off.
func (rc *reconciler) tcComponents() []statestore.Component {
	if rc.tcFiles == nil {
		return nil
	}
	var out []statestore.Component
	for _, f := range rc.tcFiles() {
		out = append(out, statestore.ParseComponents(f.Container+":"+f.Path, f.Content)...)
	}
	return out
}

// tcActorComponent returns the app's own extracted component that is loaded
// and flagged as the actor store.
func (rc *reconciler) tcActorComponent(in discovery.Instance, loaded map[string]bool) (statestore.Component, bool) {
	for _, c := range rc.tcComponents() {
		if loaded[c.Name] && actorFlag(c.Metadata) && containerPathUnder(c.Path, in.ResourcePaths) {
			return c, true
		}
	}
	return statestore.Component{}, false
}

// tcComponentFor resolves a Testcontainers store id to its component,
// translated to host-reachable addresses.
func (rc *reconciler) tcComponentFor(id string) (statestore.Component, bool) {
	for _, c := range rc.tcComponents() {
		if tcStoreID(c.Path) == id {
			translated, _ := rc.tcTranslate(c)
			return translated, true
		}
	}
	return statestore.Component{}, false
}

// tcActorRef is the store ref for the app's own extracted component. When its
// store address is a container port that isn't published, the dashboard can't
// reach it, so the ref carries a hint naming the port and container instead.
func (rc *reconciler) tcActorRef(c statestore.Component) actors.StoreRef {
	if _, unpub := rc.tcTranslate(c); unpub != nil {
		return actors.StoreRef{Name: c.Name, Hint: fmt.Sprintf(
			"This app's actor state store %q runs in a Testcontainers container, but %s to the host. "+
				"Publish port %d of %s so the dashboard can read actor state.",
			c.Name, unpub.Error(), unpub.Port, unpub.Container)}
	}
	return actors.StoreRef{ID: tcStoreID(c.Path), Name: c.Name, OK: true}
}

// tcTranslate rewrites an extracted component's store address through the
// Testcontainers address table, using the session of the container the file
// came from. Unknown hosts pass through. A store host that is a known
// container whose port isn't published also passes through, and the error
// says which port.
func (rc *reconciler) tcTranslate(c statestore.Component) (statestore.Component, *addrmap.UnpublishedError) {
	if rc.tcEnv == nil {
		return c, nil
	}
	env := rc.tcEnv()
	container, _, _ := strings.Cut(c.Path, ":")
	group := env.ContainerSession[container]
	var unpub *addrmap.UnpublishedError
	hosts := func(host string, port int) (string, bool) {
		addr, err := env.Addrs.Resolve(group, net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			if unpub == nil {
				errors.As(err, &unpub)
			}
			return "", false
		}
		return addr, true
	}
	return statestore.Translate(c, hosts, nil), unpub
}

// containerPathUnder reports whether a "<container>:<path>" sits under one of
// the "<container>:<path>" resource paths of a Testcontainers app.
func containerPathUnder(child string, parents []string) bool {
	cc, cp, ok := strings.Cut(child, ":")
	if !ok || cc == "" {
		return false
	}
	cp = path.Clean(cp)
	for _, p := range parents {
		pc, pp, ok := strings.Cut(p, ":")
		if !ok || pc != cc {
			continue
		}
		pp = path.Clean(pp)
		if cp == pp || strings.HasPrefix(cp, strings.TrimSuffix(pp, "/")+"/") {
			return true
		}
	}
	return false
}
