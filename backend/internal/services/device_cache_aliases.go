package services

// AlternateIDs maps each address and alternate id that belongs to a device
// to that device's canonical id.
func (c *DeviceCache) AlternateIDs() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]string, len(c.aliases)+len(c.ipToDevice))
	add := func(id, canonical string) {
		if _, own := c.idToDevice[id]; !own && id != canonical {
			out[id] = canonical
		}
	}
	for ip, entry := range c.ipToDevice {
		if entry != nil {
			add(ip, entry.ID)
		}
	}
	for alias, id := range c.aliases {
		if c.idToDevice[id] != nil {
			add(alias, id)
		}
	}
	return out
}
