package app

import (
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
	"github.com/hkdb/aerion/internal/logging"
)

// extensionRunner returns the named extension if it runs on its own.
func (a *App) extensionRunner(name string) coreapi.Runner {
	for _, ext := range a.knownExtensions {
		runner, ok := ext.(coreapi.Runner)
		if ok && ext.Manifest().ID == name {
			return runner
		}
	}
	return nil
}

// startExtensions starts the enabled extensions that run on their own. Mail
// works without them, so a failure is only logged.
func (a *App) startExtensions() {
	log := logging.WithComponent("app.extensions")
	for _, ext := range a.knownExtensions {
		name := ext.Manifest().ID
		runner := a.extensionRunner(name)
		if runner == nil {
			continue
		}
		enabled, err := a.settingsStore.IsExtensionEnabled(name)
		if err != nil {
			log.Error().Err(err).Str("extension", name).Msg("Failed to read whether the extension is enabled, leaving it off")
			continue
		}
		if !enabled {
			continue
		}
		if err := runner.Start(); err != nil {
			log.Error().Err(err).Str("extension", name).Msg("Failed to start extension")
		}
	}
}

// stopExtensions stops them when the app quits.
func (a *App) stopExtensions() {
	for _, ext := range a.knownExtensions {
		if runner := a.extensionRunner(ext.Manifest().ID); runner != nil {
			runner.Stop()
		}
	}
}
