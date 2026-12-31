package services

// StoredAliases maps every alternate id and address that resolves to a
// device onto that device's canonical id. Canonical ids are left out.
func (c *DeviceCache) StoredAliases() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]string, len(c.aliases)+len(c.ipToDevice))
	for ip, entry := range c.ipToDevice {
		if entry != nil && ip != entry.ID {
			out[ip] = entry.ID
		}
	}
	for alias, id := range c.aliases {
		if _, own := c.idToDevice[alias]; own {
			delete(out, alias)
			continue
		}
		if c.idToDevice[id] != nil {
			out[alias] = id
		}
	}
	for ip := range c.ipToDevice {
		if _, own := c.idToDevice[ip]; own {
			delete(out, ip)
		}
	}
	return out
}
