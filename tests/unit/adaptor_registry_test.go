package unit

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/adaptors"
)

// writeAdaptorBinary creates an executable file named after a built-in kind in a
// temporary directory.
//
// The file stands in for a shipped adaptor so the resolution order can be tested
// without building or installing a real binary.
func writeAdaptorBinary(t *testing.T, dir, kind string) string {
	t.Helper()

	path := filepath.Join(dir, adaptors.BuiltinPrefix+kind)
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	return path
}

// TestParseManifestAcceptsKindToBinary proves a manifest document maps a kind to
// a binary, because that mapping is the whole extension point.
func TestParseManifestAcceptsKindToBinary(t *testing.T) {
	manifest, err := adaptors.ParseManifest([]byte(`{"webhook":"/opt/bin/event-hub-adaptor-webhook"}`))

	require.NoError(t, err)
	binary, ok := manifest.Binary("webhook")
	require.True(t, ok)
	assert.Equal(t, "/opt/bin/event-hub-adaptor-webhook", binary)
}

// TestParseManifestTrimsNames proves surrounding whitespace is removed, so a
// hand-edited file with padded values still resolves.
func TestParseManifestTrimsNames(t *testing.T) {
	manifest, err := adaptors.ParseManifest([]byte(`{" webhook " : " /opt/bin/a "}`))

	require.NoError(t, err)
	binary, ok := manifest.Binary("webhook")
	require.True(t, ok)
	assert.Equal(t, "/opt/bin/a", binary)
}

// TestParseManifestRejectsUnusableDocuments proves a manifest that cannot be used
// is reported rather than silently accepted.
//
// An empty or malformed manifest would otherwise start the service with no
// adaptors and fail every delivery with a confusing reason.
func TestParseManifestRejectsUnusableDocuments(t *testing.T) {
	cases := map[string]string{
		"empty":      "",
		"not json":   "webhook=/opt/bin/a",
		"empty kind": `{"":"/opt/bin/a"}`,
		"empty path": `{"webhook":"  "}`,
		"not object": `["webhook"]`,
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			manifest, err := adaptors.ParseManifest([]byte(raw))
			assert.Error(t, err)
			assert.Nil(t, manifest)
		})
	}
}

// TestResolveManifestPrefersTheConfiguredBinary proves an explicit entry wins over
// the shipped default, because a deployment must be able to point one kind at its
// own build.
func TestResolveManifestPrefersTheConfiguredBinary(t *testing.T) {
	dir := t.TempDir()
	shipped := writeAdaptorBinary(t, dir, "webhook")
	configured := filepath.Join(dir, "custom-webhook")
	require.NoError(t, os.WriteFile(configured, []byte("#!/bin/sh\n"), 0o755))

	manifest, warnings := adaptors.ResolveManifest(
		[]byte(`{"webhook":"`+configured+`"}`), filepath.Join(dir, "event-hub"))

	binary, ok := manifest.Binary("webhook")
	require.True(t, ok)
	assert.Equal(t, configured, binary, "the configured binary must win")
	assert.NotContains(t, joinWarnings(warnings), shipped)
}

// TestResolveManifestFindsTheShippedAdaptorNextToTheService proves a plain build
// works with no configuration, because the operator must not have to install
// anything to use the shipped kinds.
func TestResolveManifestFindsTheShippedAdaptorNextToTheService(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shipped adaptor is a POSIX executable")
	}

	dir := t.TempDir()
	shipped := writeAdaptorBinary(t, dir, "webhook")

	manifest, _ := adaptors.ResolveManifest(nil, filepath.Join(dir, "event-hub"))

	binary, ok := manifest.Binary("webhook")
	require.True(t, ok)
	assert.Equal(t, shipped, binary)
}

// TestResolveManifestReportsAMissingAdaptorWithoutFailing proves a kind with no
// binary is reported but does not stop the service.
//
// Refusing to start would take down a working deployment over one missing
// optional binary; the gap is logged at startup and surfaces at channel creation.
func TestResolveManifestReportsAMissingAdaptorWithoutFailing(t *testing.T) {
	manifest, warnings := adaptors.ResolveManifest(
		[]byte(`{"custom":"/opt/bin/custom"}`), filepath.Join(t.TempDir(), "absent-service"))

	require.Len(t, warnings, len(adaptors.BuiltinKinds),
		"every unresolvable built-in kind must be reported")
	assert.Contains(t, joinWarnings(warnings), "webhook")
	assert.Contains(t, joinWarnings(warnings), "local_notify")

	binary, ok := manifest.Binary("custom")
	require.True(t, ok, "the configured kind must survive the warning")
	assert.Equal(t, "/opt/bin/custom", binary)
}

// TestResolveManifestReportsAnUnusableManifest proves a broken manifest is
// reported and the built-in resolution still runs.
func TestResolveManifestReportsAnUnusableManifest(t *testing.T) {
	manifest, warnings := adaptors.ResolveManifest(
		[]byte("not json"), filepath.Join(t.TempDir(), "absent-service"))

	require.NotEmpty(t, warnings)
	assert.Contains(t, joinWarnings(warnings), "manifest is unusable")
	assert.NotNil(t, manifest, "the service must not be left with nothing")
}

// TestManifestKindsAreSorted proves the kind list is stable, because an unsorted
// list would make a startup log line change shape between identical runs.
func TestManifestKindsAreSorted(t *testing.T) {
	manifest, err := adaptors.ParseManifest([]byte(`{"zeta":"/b","alpha":"/a","mid":"/m"}`))
	require.NoError(t, err)

	assert.Equal(t, []string{"alpha", "mid", "zeta"}, manifest.Kinds())
}

// TestManifestBinaryOnNil proves a nil manifest reports absence rather than
// panicking, because the router may be built without one.
func TestManifestBinaryOnNil(t *testing.T) {
	var manifest *adaptors.Manifest

	_, ok := manifest.Binary("webhook")
	assert.False(t, ok)
	assert.Nil(t, manifest.Kinds())
}

// joinWarnings joins warnings so a substring assertion reads clearly.
func joinWarnings(warnings []string) string {
	joined := ""
	for _, warning := range warnings {
		joined += warning + "\n"
	}
	return joined
}
