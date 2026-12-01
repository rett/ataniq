package leadregistry

// Managed reports whether the registry is a managed one (version 3), opened by
// OpenManaged.
func (r *Registry) Managed() bool { return r.pins != nil }

// v3 reports whether the registry reads and writes the version 3 records.
func (r *Registry) v3() bool { return r.pins != nil }

// LaunchHead returns the highest launch sequence of a binding the registry
// records: 0 for none, and always 0 for a registry that is not managed. The
// home client sends it as registry_launch_seq.
func (r *Registry) LaunchHead() (uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, ErrClosed
	}
	return r.launchSeq, nil
}
