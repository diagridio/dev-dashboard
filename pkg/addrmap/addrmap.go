package addrmap

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Container is one container as the scan saw it.
type Container struct {
	ID, Name    string
	Group       string      // compose project, or Testcontainers session id
	Service     string      // compose service ("" for Testcontainers)
	Aliases     []string    // network aliases and DNS names, all networks
	Ports       map[int]int // container tcp port -> published host port
	NetworkMode string      // raw HostConfig.NetworkMode, e.g. "container:<id>", "bridge"
}

// Table indexes the containers of one scan.
type Table struct {
	all []Container
}

// NewTable builds a Table from a scan's containers.
func NewTable(cs []Container) *Table {
	return &Table{all: append([]Container(nil), cs...)}
}

// UnpublishedError reports a known container whose port has no host mapping.
type UnpublishedError struct {
	Port      int
	Container string
}

func (e *UnpublishedError) Error() string {
	return fmt.Sprintf("port %d of %s isn't published", e.Port, e.Container)
}

// Owner follows "container:<id>" network mode to the container that owns the
// namespace. A container that owns its own namespace is returned unchanged.
func (t *Table) Owner(c Container) Container {
	if t == nil {
		return c
	}
	for i := 0; i < 8; i++ { // bounded: guards against reference cycles
		ref, ok := strings.CutPrefix(c.NetworkMode, "container:")
		if !ok || ref == "" {
			return c
		}
		next, found := t.byRef(ref)
		if !found {
			return c
		}
		c = next
	}
	return c
}

func (t *Table) byRef(ref string) (Container, bool) {
	for _, c := range t.all {
		if c.Name == ref || c.ID == ref {
			return c, true
		}
	}
	for _, c := range t.all {
		if c.ID != "" && (strings.HasPrefix(c.ID, ref) || strings.HasPrefix(ref, c.ID)) {
			return c, true
		}
	}
	return Container{}, false
}

// Find returns the container in group whose Service, Name or Aliases equal host.
func (t *Table) Find(group, host string) (Container, bool) {
	if t == nil || host == "" {
		return Container{}, false
	}
	for _, c := range t.all {
		if c.Group != group {
			continue
		}
		if c.Service == host || c.Name == host {
			return c, true
		}
		for _, a := range c.Aliases {
			if a == host {
				return c, true
			}
		}
	}
	return Container{}, false
}

// Resolve maps an in-network host:port to a host-reachable address. A nil
// *Table (container posture) and hosts that aren't containers of the group
// return addr unchanged.
func (t *Table) Resolve(group, addr string) (string, error) {
	if t == nil {
		return addr, nil
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, nil
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return addr, nil
	}
	c, ok := t.Find(group, host)
	if !ok {
		return addr, nil
	}
	owner := t.Owner(c)
	if hp, ok := owner.Ports[port]; ok {
		return net.JoinHostPort("localhost", strconv.Itoa(hp)), nil
	}
	name := c.Service
	if name == "" {
		name = c.Name
	}
	return "", &UnpublishedError{Port: port, Container: name}
}
