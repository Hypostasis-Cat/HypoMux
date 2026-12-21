package services

import (
	"context"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
)

// A profile replacement changes mode, bindings, and routing together. Keep
// it out of live sessions and serialize it with rule publication and startup.
func (s *EngineService) ReplaceLegacyProfile(rollback bool) (config.Profile, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release, err := s.acquireIdle(ctx)
	if err != nil {
		return config.Profile{}, err
	}
	defer release()
	inventory := adapterPlatformMetadata()
	var result config.Profile
	err = s.rules.WithMigration(func(cache *rulepublish.MigrationCache) error {
		var applyErr error
		if rollback {
			result, applyErr = s.settings.RollbackLegacyMigration(inventory, cache)
		} else {
			result, applyErr = s.settings.MigrateLegacy(inventory, cache)
		}
		return applyErr
	})
	return result, err
}
