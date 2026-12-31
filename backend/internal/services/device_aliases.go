package services

import "github.com/rajsinghtech/tsflow/backend/internal/database"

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

// Uncached returns a separate cache holding the stored identities this
// cache does not know, such as removed devices pruned from it whose flows
// are still retained. Rows that belong to a cached device are left out.
func (c *DeviceCache) Uncached(nodes []database.NodeMetadata) *DeviceCache {
	var missing []database.NodeMetadata
	c.mu.RLock()
	for _, n := range nodes {
		if n.NodeID == "" || c.matchLocked(&DeviceCacheEntry{ID: n.NodeID, IPs: n.IPs}) != nil {
			continue
		}
		missing = append(missing, n)
	}
	c.mu.RUnlock()
	out := NewDeviceCache()
	out.UpsertNodeMetadata(missing)
	return out
}
