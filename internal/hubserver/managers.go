// Package hubserver is the global management of this computer: the instances,
// the proxy management they are bound through, and system settings. It runs
// without a virtual machine of its own, before any instance's workbench.
package hubserver

import (
	"crypto/sha256"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// Managers builds the instance manager and proxy management of root, wired
// together: instances bind through the proxies, and a proxy an instance uses
// cannot be deleted. exe is the cage executable the instances are driven
// with; empty means the running one.
func Managers(root, exe string) (*instances.Manager, *proxyhub.Hub) {
	// Handles of configurations found on this computer stay valid across
	// processes of one root: listed by one command, imported by the next.
	key := sha256.Sum256([]byte("cage local proxy configurations\x00" + root))
	hub := &proxyhub.Hub{Root: root, LocalKey: key[:]}
	m := &instances.Manager{
		Root: root,
		Controller: instances.ExecController{Exe: exe, Probe: func(profile string) (instances.State, error) {
			state, err := workbench.ProfileState(profile)
			return instances.State{Service: state.Service, VM: state.VM}, err
		}},
		Cloner:     instances.ExecCloner(exe),
		Proxies:    hub,
		AdoptVault: workbench.AdoptSharedVault,
	}
	hub.UsedBy = m.ProxyUsers
	return m, hub
}
