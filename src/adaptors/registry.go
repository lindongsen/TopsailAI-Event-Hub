package adaptors

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// BuiltinKinds are the kinds Event Hub ships an adaptor for.
//
// They are a starting point, not a closed list: the manifest can name any kind,
// including one Event Hub has never heard of. The list exists so a default
// resolution can find the shipped adaptors without the operator configuring
// anything.
var BuiltinKinds = []string{"webhook", "local_notify", "script", "email"}

// BuiltinPrefix is the executable name prefix of a shipped adaptor.
//
// It is exported because it is part of the resolution contract: an operator
// placing a binary next to the service must know the name to give it.
const BuiltinPrefix = "event-hub-adaptor-"

// Manifest maps a channel kind to the binary that performs it.
//
// The mapping is deployment configuration, never an API field. PRD invariant 15
// forbids a caller-supplied script, and a kind-to-binary mapping that a request
// could set would make the service a remote-code-execution entry point. Only the
// process owner can write this file.
type Manifest struct {
	// Paths holds one absolute or resolvable binary path per kind.
	Paths map[string]string
}

// ParseManifest reads the manifest document.
//
// The document is a JSON object mapping a kind to a binary path. A JSON object
// rather than one variable per kind is what lets an operator add a third adaptor
// without an Event Hub code change, and it lets one be removed, which a
// per-kind variable cannot express.
func ParseManifest(raw []byte) (*Manifest, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, fmt.Errorf("manifest is empty")
	}

	var paths map[string]string
	if err := json.Unmarshal([]byte(trimmed), &paths); err != nil {
		return nil, fmt.Errorf("manifest is not a JSON object of kind to binary path: %w", err)
	}

	manifest := &Manifest{Paths: make(map[string]string, len(paths))}
	for kind, binary := range paths {
		normalizedKind := strings.TrimSpace(kind)
		if normalizedKind == "" {
			return nil, fmt.Errorf("manifest contains a kind with an empty name")
		}
		if strings.TrimSpace(binary) == "" {
			return nil, fmt.Errorf("manifest kind %q has an empty binary path", normalizedKind)
		}
		manifest.Paths[normalizedKind] = strings.TrimSpace(binary)
	}
	return manifest, nil
}

// ResolveManifest builds the manifest from configuration, filling in the shipped
// adaptors that the configuration did not name.
//
// The resolution order for an unnamed built-in kind is the directory holding the
// service binary, then PATH. That order is what makes a plain build work without
// the operator setting anything, while still letting a deployment override a
// single kind by naming it explicitly.
//
// A built-in kind that cannot be resolved is reported rather than fatal. The
// service still starts and still serves the other kinds, because refusing to
// start would take down a working deployment over one missing optional binary.
// The gap is logged at startup and surfaces loudly at channel creation.
func ResolveManifest(configured []byte, executablePath string) (*Manifest, []string) {
	manifest, err := ParseManifest(configured)
	if err != nil {
		// An unparseable manifest is a deployment error. It is reported through
		// the returned warnings so the caller can log it, and the built-in
		// resolution still runs so the service is not left with nothing.
		manifest = &Manifest{Paths: map[string]string{}}
	}

	var warnings []string
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("action adaptor manifest is unusable: %v", err))
	}

	for _, kind := range BuiltinKinds {
		if _, named := manifest.Paths[kind]; named {
			continue
		}
		if resolved, ok := resolveBuiltin(kind, executablePath); ok {
			manifest.Paths[kind] = resolved
			continue
		}
		warnings = append(warnings, fmt.Sprintf(
			"no adaptor binary found for kind %q; channels of that kind will be rejected", kind))
	}
	return manifest, warnings
}

// resolveBuiltin looks for a shipped adaptor next to the service binary, then on
// PATH.
//
// The name is derived from the kind so the convention is one rule rather than a
// table that can drift from the manifest.
func resolveBuiltin(kind, executablePath string) (string, bool) {
	name := BuiltinPrefix + kind

	if strings.TrimSpace(executablePath) != "" {
		candidate := filepath.Join(filepath.Dir(executablePath), name)
		if isExecutable(candidate) {
			return candidate, true
		}
	}

	if found, err := exec.LookPath(name); err == nil && found != "" {
		return found, true
	}
	return "", false
}

// isExecutable reports whether the path is a regular file that can be run.
//
// A directory or a non-executable file is not a usable adaptor, and treating it
// as one would produce a confusing spawn error at delivery time instead of a
// clear absence at startup.
func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

// Binary returns the binary configured for a kind.
func (m *Manifest) Binary(kind string) (string, bool) {
	if m == nil {
		return "", false
	}
	binary, ok := m.Paths[strings.TrimSpace(kind)]
	return binary, ok
}

// Kinds returns the sorted kinds this manifest can serve.
//
// Sorted because a map has no order, and an unsorted list would make a startup
// log line and a health report change shape between identical runs.
func (m *Manifest) Kinds() []string {
	if m == nil {
		return nil
	}
	kinds := make([]string, 0, len(m.Paths))
	for kind := range m.Paths {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return kinds
}
