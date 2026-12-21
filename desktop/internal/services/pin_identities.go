package services

// PinIdentities is called by the single profile owner on startup. Old
// configurations stored aliases. Migrate only one-to-one matches and never
// remap a previously pinned GUID to another device with the same alias.
func (s *AdapterService) PinIdentities() error {
	return s.settings.PinIdentities(adapterPlatformMetadata())
}
