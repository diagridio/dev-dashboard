// Package addrmap resolves in-network container addresses (such as
// "redis:6379" in a Compose file) to addresses reachable from the host,
// using the published ports a container scan already collected.
package addrmap
