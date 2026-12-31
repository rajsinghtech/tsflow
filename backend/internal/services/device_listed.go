package services

// InDeviceList reports whether id is a device from the latest Tailscale
// device list, as opposed to one known only from stored flow metadata.
func (c *DeviceCache) InDeviceList(id string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry := c.deviceLocked(id)
	return entry != nil && entry.fromAPI
}
