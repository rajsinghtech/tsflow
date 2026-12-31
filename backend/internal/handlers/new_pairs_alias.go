package handlers

import (
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

// newPairAliases lets the new-pair query treat rows stored under a device's
// address or older id as that device.
func newPairAliases(poller *services.Poller) map[string]string {
	if poller == nil || poller.GetDeviceCache() == nil {
		return nil
	}
	aliases := poller.GetDeviceCache().AlternateIDs()
	for id := range aliases {
		if _, shared := pseudoEndpointLabel(id); shared {
			delete(aliases, id)
		}
	}
	return aliases
}

// resolveNewPairs reports both ends under their canonical ids and names, and
// merges rows of one pair stored under several ids on the same page.
func (h *Handlers) resolveNewPairs(poller *services.Poller, aliases map[string]string, pairs []database.NewPair) []database.NewPair {
	if poller == nil {
		return pairs
	}
	end := func(id, stored string) (string, string) {
		canonical := id
		if c, ok := aliases[id]; ok {
			canonical = c
		}
		if stored == "" || canonical != id {
			if name := h.resolveNodeName(poller, canonical); name != "" {
				stored = name
			}
		}
		return canonical, stored
	}
	out := make([]database.NewPair, 0, len(pairs))
	index := make(map[[2]string]int, len(pairs))
	for _, p := range pairs {
		p.SrcNodeID, p.SrcHostname = end(p.SrcNodeID, p.SrcHostname)
		p.DstNodeID, p.DstHostname = end(p.DstNodeID, p.DstHostname)
		key := [2]string{p.SrcNodeID, p.DstNodeID}
		if key[1] < key[0] {
			key[0], key[1] = key[1], key[0]
		}
		i, ok := index[key]
		if !ok {
			index[key] = len(out)
			out = append(out, p)
			continue
		}
		m := &out[i]
		tx, rx := p.TxBytes, p.RxBytes
		if m.SrcNodeID != p.SrcNodeID {
			tx, rx = rx, tx
		}
		m.TxBytes += tx
		m.RxBytes += rx
		m.TotalBytes += p.TotalBytes
		m.FlowCount += p.FlowCount
		if p.FirstSeen.Before(m.FirstSeen) {
			m.FirstSeen = p.FirstSeen
		}
	}
	return out
}
