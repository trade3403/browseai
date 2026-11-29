package main

// The mapping is an immutable in-memory snapshot from trusted provisioning.
// It does not create accounts or establish persistence across node restarts.
type browserRuntimeBinding struct {
	Grant    browserProfileGrant
	Identity browserRuntimeIdentity
}

type browserRuntimeMap struct {
	bindings map[browserProfileGrant]browserRuntimeIdentity
}

func newBrowserRuntimeMap(entries []browserRuntimeBinding) (*browserRuntimeMap, error) {
	if len(entries) == 0 || len(entries) > 256 {
		return nil, errBrowserNode
	}
	ids := make([]browserRuntimeIdentity, 0, len(entries))
	bindings := make(map[browserProfileGrant]browserRuntimeIdentity, len(entries))
	for _, entry := range entries {
		if !validBrowserProfileGrant(entry.Grant) {
			return nil, errBrowserNode
		}
		if _, exists := bindings[entry.Grant]; exists {
			return nil, errBrowserNode
		}
		bindings[entry.Grant] = entry.Identity
		ids = append(ids, entry.Identity)
	}
	if err := validateBrowserRuntimeIdentities(ids); err != nil {
		return nil, errBrowserNode
	}
	return &browserRuntimeMap{bindings: bindings}, nil
}

func (m *browserRuntimeMap) resolve(grant browserProfileGrant) (browserRuntimeIdentity, error) {
	if m == nil || !validBrowserProfileGrant(grant) {
		return browserRuntimeIdentity{}, errBrowserNode
	}
	id, ok := m.bindings[grant]
	if !ok {
		return browserRuntimeIdentity{}, errBrowserNode
	}
	if _, err := browserRuntimeCredential(id); err != nil {
		return browserRuntimeIdentity{}, errBrowserNode
	}
	return id, nil
}
