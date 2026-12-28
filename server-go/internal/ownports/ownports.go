// Package ownports is the TCP ports Alma's own servers listen on in this
// process tree: the public port and the Node child's. The web tools ask it
// (providers' webguard.go) so that they never open Alma's own API.
package ownports

import (
	"net/url"
	"os"
	"strconv"
	"sync"
)

var ports sync.Map // int -> struct{}

// Add notes a port one of Alma's servers listens on. A child that restarts
// on another port adds that one too; an old one stays, which costs nothing.
func Add(port int) {
	if port > 0 {
		ports.Store(port, struct{}{})
	}
}

// Has reports whether port is one of Alma's own.
func Has(port int) bool {
	if port <= 0 {
		return false
	}
	if _, ok := ports.Load(port); ok {
		return true
	}
	for _, k := range []string{"ALMA_PORT", "ALMA_LISTEN_PORT"} {
		if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n == port {
			return true
		}
	}
	if u, err := url.Parse(os.Getenv("ALMA_API_URL")); err == nil && u.Port() == strconv.Itoa(port) {
		return true
	}
	return false
}
