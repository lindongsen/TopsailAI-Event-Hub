package routes

import (
	"os"
	"time"

	"event_hub/src/adaptors"
	"event_hub/src/config"
	"event_hub/src/utils"
)

// BuildAdaptorRouter resolves the kind-to-binary manifest and builds the router
// that drives the adaptors.
//
// It is exported because it is the seam's entry point: the wiring that turns
// deployment configuration into the process boundary a channel kind is
// performed across. BuildDependencies calls it, and a test that needs to prove
// the wiring behaves correctly must be able to reach it without constructing a
// whole dependency graph.
//
// A manifest the operator configured but that cannot be read is fatal. Silently
// falling back to the shipped adaptors would hide a deployment mistake behind a
// service that appears to work, and the mistake would only surface when a
// delivery failed. A built-in kind whose binary is missing is not fatal: the
// service still serves the other kinds, and the gap is logged here and enforced
// at channel creation.
func BuildAdaptorRouter(cfg *config.Config) (*adaptors.Router, error) {
	configured, err := cfg.ActionAdaptorManifestBytes()
	if err != nil {
		return nil, err
	}

	executablePath, execErr := os.Executable()
	if execErr != nil {
		// The executable path only widens where a shipped adaptor is looked
		// for. Failing to read it leaves PATH resolution intact, so it is
		// reported and the build continues.
		utils.Warn("cannot determine the service executable path; adaptor resolution falls back to PATH", map[string]any{
			"error": execErr.Error(),
		})
		executablePath = ""
	}

	manifest, warnings := adaptors.ResolveManifest(configured, executablePath)
	for _, warning := range warnings {
		utils.Warn("action adaptor resolution", map[string]any{"detail": warning})
	}
	utils.Info("action adaptors resolved", map[string]any{
		"kinds": manifest.Kinds(),
	})

	return adaptors.NewRouter(manifest, time.Duration(cfg.DeliveryTimeoutSeconds)*time.Second), nil
}
