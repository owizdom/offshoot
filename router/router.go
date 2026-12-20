// Package router holds the pure routing decisions of the local API.
package router

import (
	"net"
	"net/netip"
)

// Route says where a request may go when the local engine cannot take it.
type Route string

const (
	// Local keeps every request on this machine.
	Local Route = "local"
	// Mine forwards to the owner's own Darkbloom machines.
	Mine Route = "mine"
	// MineFirst prefers the owner's machines, then the network.
	MineFirst Route = "mine-first"
)

// Plan is what to do when the local engine cannot take a request.
type Plan struct {
	Forward bool   // pass the request on
	Header  string // X-Darkbloom-Route value: "self" or "prefer"
}

var forwardable = map[string]bool{
	"/v1/chat/completions": true,
	"/chat/completions":    true,
	"/v1/completions":      true,
	"/completions":         true,
	"/v1/responses":        true,
	"/responses":           true,
}

// Decide returns the plan for a request whose local answer had localStatus.
func Decide(route Route, hasKey, peerLoopback bool, method, path string, localStatus int) Plan {
	if route == Local || !hasKey || method != "POST" || !forwardable[path] {
		return Plan{}
	}
	switch localStatus {
	case 404, 429, 503:
	default:
		return Plan{}
	}
	if Effective(route, peerLoopback) == MineFirst {
		return Plan{Forward: true, Header: "prefer"}
	}
	return Plan{Forward: true, Header: "self"}
}

// Effective returns the route in force for a peer: mine-first is downgraded
// to mine for a peer that is not loopback.
func Effective(route Route, peerLoopback bool) Route {
	if route == MineFirst && !peerLoopback {
		return Mine
	}
	return route
}

// IsLoopback classifies a peer address ("ip:port" or "[ip]:port").
func IsLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.Unmap().IsLoopback()
}
