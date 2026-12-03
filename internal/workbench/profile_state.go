package workbench

// ProfileRuntime is what runs for one profile on this host.
type ProfileRuntime struct {
	// Service reports a control service that holds the profile's lock.
	Service bool `json:"service"`
	// VM reports a running environment, whether or not the service is up
	// (an orphaned VM keeps running after its service has ended).
	VM bool `json:"vm"`
}

// ProfileState probes the profile without starting anything. It takes the
// control lock only to test it, as `cage status` does.
func ProfileState(profile string) (ProfileRuntime, error) {
	free, err := controllerLockStatus(profile)
	if err != nil {
		return ProfileRuntime{}, err
	}
	running, err := controllerVMState(profile)
	return ProfileRuntime{Service: !free, VM: running}, err
}
