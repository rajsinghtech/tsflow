package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// TrafficByteTotal is transmitted and received bytes for one series.
type TrafficByteTotal struct {
	TxBytes int64 `json:"txBytes"`
	RxBytes int64 `json:"rxBytes"`
}

// TimelineBucket is one device's bytes in a time bucket, split by traffic type.
// Physical is omitted unless the caller asked for physical traffic.
type TimelineBucket struct {
	Time     time.Time         `json:"time"`
	Seconds  int64             `json:"seconds,omitempty"`
	Virtual  TrafficByteTotal  `json:"virtual"`
	Subnet   TrafficByteTotal  `json:"subnet"`
	Exit     TrafficByteTotal  `json:"exit"`
	Physical *TrafficByteTotal `json:"physical,omitempty"`
}

// TimelinePeer is one peer of a device over the window.
type TimelinePeer struct {
	PeerID     string `json:"peerId"`
	Hostname   string `json:"hostname"`
	TxBytes    int64  `json:"txBytes"`
	RxBytes    int64  `json:"rxBytes"`
	TotalBytes int64  `json:"totalBytes"`
	FlowCount  int64  `json:"flowCount"`
}

// DeviceTimeline is bytes over time for one device, plus one page of peers.
type DeviceTimeline struct {
	NodeID        string           `json:"nodeId"`
	Hostname      string           `json:"hostname"`
	BucketSeconds int64            `json:"bucketSeconds"`
	Buckets       []TimelineBucket `json:"buckets"`
	Peers         []TimelinePeer   `json:"peers"`
	HasMore       bool             `json:"hasMore"`
}

// TimelineQuery pages the peer list. Limit <= 0 selects the ranked default.
// An empty TrafficTypes list leaves out physical traffic.
type TimelineQuery struct {
	Limit        int
	Offset       int
	TrafficTypes []string
}

// GetDeviceTimeline reads one device's bytes over time and its top peers.
// Complete hours come from node_pair_hours. A window of two hours or less
// stays on minute rows so the chart can keep one-minute buckets. Peer pages
// are ordered by volume descending.
func (s *SQLiteStore) GetDeviceTimeline(ctx context.Context, tailnetID, nodeID string, start, end time.Time, query TimelineQuery) (*DeviceTimeline, error) {
	if err := checkTailnetID(tailnetID); err != nil {
		return nil, err
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return nil, fmt.Errorf("node is required")
	}
	startUnix, endUnix, err := nodePairBounds(start, end)
	if err != nil {
		return nil, err
	}
	limit := query.Limit
	if limit <= 0 {
		limit = RankDefaultLimit
	}
	if limit > RankMaxLimit {
		limit = RankMaxLimit
	}
	if query.Offset < 0 || query.Offset > RankMaxOffset {
		return nil, fmt.Errorf("offset must be a non-negative integer no larger than %d", RankMaxOffset)
	}
	bucketSeconds := resolveBucketSize(endUnix - startUnix)

	tx, err := s.beginRead(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	plan, err := s.hourPlan(ctx, tx, tailnetID, startUnix, endUnix, bucketSeconds)
	if err != nil {
		return nil, err
	}
	if _, _, bucketSeconds, err = s.tieredBuckets(ctx, tx, tailnetID, startUnix, endUnix, bucketSeconds); err != nil {
		return nil, err
	}
	ids, mergedHostname, err := deviceAliases(ctx, tx, tailnetID, nodeID)
	if err != nil {
		return nil, err
	}
	in, idArgs := idList(ids)
	clause, typeArgs := countedTrafficClause(query.TrafficTypes)
	extra := clause + " AND (src_node_id IN " + in + " OR dst_node_id IN " + in + ")"
	extraArgs := append(append(append([]any{}, typeArgs...), idArgs...), idArgs...)
	source, args := plan.unionPairRows(tailnetID,
		"bucket, src_node_id, dst_node_id, traffic_type, tx_bytes, rx_bytes, flow_count",
		"bucket, src_node_id, dst_node_id, traffic_type, tx_bytes, rx_bytes, flow_count",
		extra, extraArgs,
	)
	result := &DeviceTimeline{
		NodeID:        nodeID,
		BucketSeconds: bucketSeconds,
		Buckets:       []TimelineBucket{},
		Peers:         []TimelinePeer{},
	}
	result.Hostname, err = lookupHostname(ctx, tx, tailnetID, nodeID)
	if err != nil {
		return nil, err
	}
	if result.Hostname == "" {
		result.Hostname = mergedHostname
	}
	if source == "" {
		return result, nil
	}
	includePhysical := timelineIncludesPhysical(query.TrafficTypes)
	buckets, err := queryTimelineBuckets(ctx, tx, source, args, ids, bucketSeconds, includePhysical)
	if err != nil {
		return nil, err
	}
	peers, hasMore, err := queryTimelinePeers(ctx, tx, source, args, tailnetID, ids, limit, query.Offset)
	if err != nil {
		return nil, err
	}
	if buckets != nil {
		result.Buckets = buckets
	}
	if peers != nil {
		result.Peers = peers
	}
	result.HasMore = hasMore
	return result, nil
}

func timelineIncludesPhysical(trafficTypes []string) bool {
	for _, trafficType := range trafficTypes {
		if trafficType == "physical" {
			return true
		}
	}
	return false
}

func lookupHostname(ctx context.Context, q queryRower, tailnetID, nodeID string) (string, error) {
	var hostname string
	err := q.QueryRowContext(ctx, `
		SELECT COALESCE(NULLIF(hostname, ''), NULLIF(name, ''), '')
		FROM node_metadata
		WHERE tailnet_id = ? AND node_id = ?
	`, tailnetID, nodeID).Scan(&hostname)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to query device hostname: %w", err)
	}
	return hostname, nil
}

func queryTimelineBuckets(ctx context.Context, q queryRower, source string, args []any, ids []string, bucketSeconds int64, includePhysical bool) ([]TimelineBucket, error) {
	in, idArgs := idList(ids)
	statement := fmt.Sprintf(`
		WITH pair_rows AS (%s)
		SELECT b, traffic_type, COALESCE(SUM(tx), 0), COALESCE(SUM(rx), 0)
		FROM (
			SELECT (bucket / %d) * %d AS b, traffic_type, tx_bytes AS tx, rx_bytes AS rx
			FROM pair_rows
			WHERE src_node_id IN %s
			UNION ALL
			SELECT (bucket / %d) * %d AS b, traffic_type, rx_bytes AS tx, tx_bytes AS rx
			FROM pair_rows
			WHERE dst_node_id IN %s AND src_node_id NOT IN %s
		) AS directed
		GROUP BY b, traffic_type
		ORDER BY b ASC, traffic_type ASC
	`, source, bucketSeconds, bucketSeconds, in, bucketSeconds, bucketSeconds, in, in)
	queryArgs := append(append(append(append([]any{}, args...), idArgs...), idArgs...), idArgs...)
	rows, err := q.QueryContext(ctx, statement, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("failed to query device timeline: %w", err)
	}
	defer rows.Close()

	byBucket := map[int64]*TimelineBucket{}
	var order []int64
	for rows.Next() {
		var bucket int64
		var trafficType string
		var tx, rx int64
		if err := rows.Scan(&bucket, &trafficType, &tx, &rx); err != nil {
			return nil, fmt.Errorf("failed to scan device timeline: %w", err)
		}
		item := byBucket[bucket]
		if item == nil {
			item = &TimelineBucket{Time: time.Unix(bucket, 0).UTC()}
			if includePhysical {
				item.Physical = &TrafficByteTotal{}
			}
			byBucket[bucket] = item
			order = append(order, bucket)
		}
		addTimelineBytes(item, trafficType, tx, rx, includePhysical)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to query device timeline: %w", err)
	}
	buckets := make([]TimelineBucket, 0, len(order))
	for _, bucket := range order {
		buckets = append(buckets, *byBucket[bucket])
	}
	return buckets, nil
}

func addTimelineBytes(bucket *TimelineBucket, trafficType string, tx, rx int64, includePhysical bool) {
	switch trafficType {
	case "virtual":
		bucket.Virtual.TxBytes += tx
		bucket.Virtual.RxBytes += rx
	case "subnet":
		bucket.Subnet.TxBytes += tx
		bucket.Subnet.RxBytes += rx
	case "exit":
		bucket.Exit.TxBytes += tx
		bucket.Exit.RxBytes += rx
	case "physical":
		if !includePhysical {
			return
		}
		if bucket.Physical == nil {
			bucket.Physical = &TrafficByteTotal{}
		}
		bucket.Physical.TxBytes += tx
		bucket.Physical.RxBytes += rx
	}
}

func queryTimelinePeers(ctx context.Context, q queryRower, source string, args []any, tailnetID string, ids []string, limit, offset int) ([]TimelinePeer, bool, error) {
	in, idArgs := idList(ids)
	statement := fmt.Sprintf(`
		WITH pair_rows AS (%[1]s)
		SELECT ranked.peer_id,
		       COALESCE(NULLIF(m.hostname, ''), NULLIF(m.name, ''), ''),
		       COALESCE(ranked.tx, 0),
		       COALESCE(ranked.rx, 0),
		       COALESCE(ranked.total, 0),
		       COALESCE(ranked.flows, 0)
		FROM (
			SELECT peer_id,
			       SUM(tx) AS tx,
			       SUM(rx) AS rx,
			       SUM(tx) + SUM(rx) AS total,
			       SUM(flows) AS flows
			FROM (
				SELECT dst_node_id AS peer_id, SUM(tx_bytes) AS tx, SUM(rx_bytes) AS rx, SUM(flow_count) AS flows
				FROM pair_rows
				WHERE src_node_id IN %[2]s AND dst_node_id NOT IN %[2]s
				GROUP BY dst_node_id
				UNION ALL
				SELECT src_node_id AS peer_id, SUM(rx_bytes) AS tx, SUM(tx_bytes) AS rx, SUM(flow_count) AS flows
				FROM pair_rows
				WHERE dst_node_id IN %[2]s AND src_node_id NOT IN %[2]s
				GROUP BY src_node_id
			) AS directed
			GROUP BY peer_id
			ORDER BY total DESC, peer_id ASC
			LIMIT ? OFFSET ?
		) AS ranked
		LEFT JOIN node_metadata AS m
		  ON m.tailnet_id = ? AND m.node_id = ranked.peer_id
		ORDER BY ranked.total DESC, ranked.peer_id ASC
	`, source, in)
	queryArgs := append(append([]any{}, args...), idArgs...)
	queryArgs = append(queryArgs, idArgs...)
	queryArgs = append(queryArgs, idArgs...)
	queryArgs = append(queryArgs, idArgs...)
	queryArgs = append(queryArgs, limit+1, offset, tailnetID)
	rows, err := q.QueryContext(ctx, statement, queryArgs...)
	if err != nil {
		return nil, false, fmt.Errorf("failed to query device peers: %w", err)
	}
	defer rows.Close()
	peers := make([]TimelinePeer, 0)
	for rows.Next() {
		var peer TimelinePeer
		if err := rows.Scan(&peer.PeerID, &peer.Hostname, &peer.TxBytes, &peer.RxBytes, &peer.TotalBytes, &peer.FlowCount); err != nil {
			return nil, false, fmt.Errorf("failed to scan device peer: %w", err)
		}
		peers = append(peers, peer)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("failed to query device peers: %w", err)
	}
	if len(peers) > limit {
		return peers[:limit], true, nil
	}
	return peers, false, nil
}

// maxDeviceAliases bounds the ids one device can expand to. A device has its
// stable id plus at most a numeric flow-log id, so this only guards odd data.
const maxDeviceAliases = 16

// deviceAliases returns every stored id of the device nodeID names, nodeID
// first. A device seen as a numeric flow-log id and as a stable device-list id
// is one device, the same merge the ranked tables and the Me tab use, so the
// timeline counts traffic stored under either id.
//
// Only rows that share a Tailscale address with nodeID can merge with it, so
// just those rows are read instead of the whole tailnet.
func deviceAliases(ctx context.Context, q queryRower, tailnetID, nodeID string) ([]string, string, error) {
	self, err := loadNodeMetadataWhere(ctx, q, tailnetID, "m.node_id = ?", nodeID)
	if err != nil {
		return nil, "", err
	}
	if len(self) == 0 {
		return []string{nodeID}, "", nil
	}
	var addresses []string
	for _, ip := range cleanStrings(self[0].IPs) {
		if isTailscaleIP(ip) {
			addresses = append(addresses, ip)
		}
	}
	rows := self
	if len(addresses) > 0 {
		in, args := idList(addresses)
		rows, err = loadNodeMetadataWhere(ctx, q, tailnetID,
			"m.node_id = ? OR EXISTS (SELECT 1 FROM json_each(m.ips) WHERE json_each.value IN "+in+")",
			append([]any{nodeID}, args...)...)
		if err != nil {
			return nil, "", err
		}
	}
	devices := mergeMetadata(rows)
	for _, device := range devices {
		if !containsString(device.ids, nodeID) {
			continue
		}
		ids := []string{nodeID}
		for _, id := range device.ids {
			if id != nodeID && len(ids) < maxDeviceAliases {
				ids = append(ids, id)
			}
		}
		hostname := device.hostname
		if hostname == "" {
			hostname = device.name
		}
		return ids, hostname, nil
	}
	return []string{nodeID}, "", nil
}

// idList renders "(?, ?, ...)" for ids and the matching arguments.
func idList(ids []string) (string, []any) {
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i] = id
		marks[i] = "?"
	}
	return "(" + strings.Join(marks, ", ") + ")", args
}
