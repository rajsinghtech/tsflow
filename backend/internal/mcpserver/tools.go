package mcpserver

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
)

var closedWorld = false

func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:         title,
		ReadOnlyHint:  true,
		OpenWorldHint: &closedWorld,
	}
}

type listTailnetsIn struct{}

type whoamiIn struct{}

type whoamiOut struct {
	AccessControl bool                `json:"accessControl" jsonschema:"False when tsflow runs without access control. Every tailnet and device is then visible and the identity fields are empty."`
	Login         string              `json:"login,omitempty"`
	Name          string              `json:"name,omitempty"`
	Node          string              `json:"node,omitempty"`
	Groups        []string            `json:"groups,omitempty"`
	Tailnets      []string            `json:"tailnets,omitempty" jsonschema:"Tailnet ids this viewer may query. * means every configured tailnet."`
	Autoscope     string              `json:"autoscope"`
	DeviceScope   *access.DeviceScope `json:"deviceScope,omitempty" jsonschema:"Owners and tags that scope=mine keeps. Absent when there is no autoscope."`
	DefaultScope  string              `json:"defaultScope" jsonschema:"The scope tools use when scope is omitted: mine or all."`
}

type searchDevicesIn struct {
	Tailnet     string `json:"tailnet,omitempty" jsonschema:"Tailnet id. Omit when one tailnet is configured, or when the id default is permitted. Required when several tailnets are configured and default is not permitted."`
	Query       string `json:"query,omitempty" jsonschema:"Case-insensitive match against device name, hostname, IP address, tag, or user login. Empty lists visible devices."`
	Scope       string `json:"scope,omitempty" jsonschema:"Device view. mine applies the viewer's identity autoscope and is the default when autoscope is user or groups. all clears that filter and returns every device in the permitted tailnets. A tailnet outside the allowlist is still denied."`
	Limit       int    `json:"limit,omitempty" jsonschema:"Maximum rows. Defaults to 20 and is clamped to 100."`
	Offset      int    `json:"offset,omitempty" jsonschema:"Rows to skip. Defaults to 0 and cannot exceed 1000."`
	AllTailnets bool   `json:"allTailnets,omitempty" jsonschema:"Search every tailnet this viewer may query. Leave tailnet empty. Each device then names its tailnet."`
}

type getDeviceIn struct {
	Tailnet string `json:"tailnet,omitempty" jsonschema:"Tailnet id. Omit when one tailnet is configured, or when the id default is permitted. Required when several tailnets are configured and default is not permitted."`
	Device  string `json:"device" jsonschema:"Device id, hostname, name, or IP address."`
	Scope   string `json:"scope,omitempty" jsonschema:"Device view. mine applies the viewer's identity autoscope and is the default when autoscope is user or groups. all clears that filter and returns every device in the permitted tailnets. A tailnet outside the allowlist is still denied."`
}

type rankedIn struct {
	Tailnet      string   `json:"tailnet,omitempty" jsonschema:"Tailnet id. Omit when one tailnet is configured, or when the id default is permitted. Required when several tailnets are configured and default is not permitted."`
	Start        string   `json:"start,omitempty" jsonschema:"Window start. RFC3339 such as 2026-01-02T15:04:05Z (a time without a zone is UTC), or relative to now such as now-2h, 2h ago, last 24h, or 7d. Defaults to one hour before end."`
	End          string   `json:"end,omitempty" jsonschema:"Window end, in the same forms as start (now, now-1h, RFC3339). Defaults to now. Future times are clamped to now. The window cannot exceed 7 days."`
	TrafficTypes []string `json:"trafficTypes,omitempty" jsonschema:"Traffic types to include: virtual, subnet, exit, physical. Omitted means virtual, subnet, and exit. The TSFlow UI shows virtual and subnet by default, so pass [virtual, subnet] to match its numbers. Physical transport is excluded unless this list contains physical. DERP relays are labeled DERP relay."`
	Scope        string   `json:"scope,omitempty" jsonschema:"Device view. mine applies the viewer's identity autoscope and is the default when autoscope is user or groups. all clears that filter and returns every device in the permitted tailnets. A tailnet outside the allowlist is still denied."`
	Sort         string   `json:"sort,omitempty" jsonschema:"Order by bytes (default) or flows."`
	Limit        int      `json:"limit,omitempty" jsonschema:"Maximum rows. Defaults to 20 and is clamped to 100."`
	Offset       int      `json:"offset,omitempty" jsonschema:"Rows to skip. Defaults to 0 and cannot exceed 1000."`

	Port int    `json:"port,omitempty" jsonschema:"Only traffic on this service port (1-65535), TCP or UDP. Byte counts then cover that port alone. flowCount counts every flow in the stored intervals that carried the port, so it is an upper bound. Only the 20 busiest ports per pair and minute are stored, so quieter ports can be missing. Anonymized exit traffic has no ports. Ports are not indexed: keep the window short on busy tailnets."`
	Tag  string `json:"tag,omitempty" jsonschema:"Only devices with exactly this tag, such as tag:web or web. top_talkers keeps those devices; top_pairs keeps pairs where either end matches. With user, keeps tagged devices that login registered."`
	User string `json:"user,omitempty" jsonschema:"Only untagged devices owned by exactly this login, such as alice@example.com. Tagged devices that login registered are left out unless tag is also set. top_talkers keeps those devices; top_pairs keeps pairs where either end matches."`
}

type flowsBetweenIn struct {
	Tailnet      string   `json:"tailnet,omitempty" jsonschema:"Tailnet id. Omit when one tailnet is configured, or when the id default is permitted. Required when several tailnets are configured and default is not permitted."`
	Start        string   `json:"start,omitempty" jsonschema:"Window start. RFC3339 such as 2026-01-02T15:04:05Z (a time without a zone is UTC), or relative to now such as now-2h, 2h ago, last 24h, or 7d. Defaults to one hour before end."`
	End          string   `json:"end,omitempty" jsonschema:"Window end, in the same forms as start (now, now-1h, RFC3339). Defaults to now. Future times are clamped to now. The window cannot exceed 7 days."`
	TrafficTypes []string `json:"trafficTypes,omitempty" jsonschema:"Traffic types to include: virtual, subnet, exit, physical. Omitted means virtual, subnet, and exit. The TSFlow UI shows virtual and subnet by default, so pass [virtual, subnet] to match its numbers. Physical transport is excluded unless this list contains physical. DERP relays are labeled DERP relay."`
	A            string   `json:"a" jsonschema:"First endpoint: device id, hostname, name, IP, or CIDR."`
	B            string   `json:"b" jsonschema:"Second endpoint: device id, hostname, name, IP, or CIDR."`
	Scope        string   `json:"scope,omitempty" jsonschema:"Device view. mine applies the viewer's identity autoscope and is the default when autoscope is user or groups. all clears that filter and returns every device in the permitted tailnets. A tailnet outside the allowlist is still denied."`
	Limit        int      `json:"limit,omitempty" jsonschema:"Maximum flow rows. Defaults to 20 and is clamped to 100."`

	Port int    `json:"port,omitempty" jsonschema:"Only traffic on this service port (1-65535), TCP or UDP. Byte counts then cover that port alone. flowCount counts every flow in the stored intervals that carried the port, so it is an upper bound. Only the 20 busiest ports per pair and minute are stored, so quieter ports can be missing. Anonymized exit traffic has no ports. Ports are not indexed: keep the window short on busy tailnets."`
	Tag  string `json:"tag,omitempty" jsonschema:"Only devices with exactly this tag, such as tag:web or web. Keeps flows where either end matches. With user, keeps tagged devices that login registered."`
	User string `json:"user,omitempty" jsonschema:"Only untagged devices owned by exactly this login, such as alice@example.com. Tagged devices that login registered are left out unless tag is also set. Keeps flows where either end matches."`
}

type deviceIn struct {
	Tailnet      string   `json:"tailnet,omitempty" jsonschema:"Tailnet id. Omit when one tailnet is configured, or when the id default is permitted. Required when several tailnets are configured and default is not permitted."`
	Start        string   `json:"start,omitempty" jsonschema:"Window start. RFC3339 such as 2026-01-02T15:04:05Z (a time without a zone is UTC), or relative to now such as now-2h, 2h ago, last 24h, or 7d. Defaults to one hour before end."`
	End          string   `json:"end,omitempty" jsonschema:"Window end, in the same forms as start (now, now-1h, RFC3339). Defaults to now. Future times are clamped to now. The window cannot exceed 7 days."`
	TrafficTypes []string `json:"trafficTypes,omitempty" jsonschema:"Traffic types to include: virtual, subnet, exit, physical. Omitted means virtual, subnet, and exit. The TSFlow UI shows virtual and subnet by default, so pass [virtual, subnet] to match its numbers. Physical transport is excluded unless this list contains physical. DERP relays are labeled DERP relay."`
	Device       string   `json:"device" jsonschema:"Device id, hostname, name, or IP address. With scope=all, also an address or node id seen only in flows, such as a subnet host."`
	Scope        string   `json:"scope,omitempty" jsonschema:"Device view. mine applies the viewer's identity autoscope and is the default when autoscope is user or groups. all clears that filter and returns every device in the permitted tailnets. A tailnet outside the allowlist is still denied."`
	Limit        int      `json:"limit,omitempty" jsonschema:"Maximum peers. Defaults to 20 and is clamped to 100."`
	Offset       int      `json:"offset,omitempty" jsonschema:"Peers to skip. Defaults to 0 and cannot exceed 1000."`

	Port int    `json:"port,omitempty" jsonschema:"Only traffic on this service port (1-65535), TCP or UDP. Byte counts then cover that port alone. flowCount counts every flow in the stored intervals that carried the port, so it is an upper bound. Only the 20 busiest ports per pair and minute are stored, so quieter ports can be missing. Anonymized exit traffic has no ports. Ports are not indexed: keep the window short on busy tailnets."`
	Tag  string `json:"tag,omitempty" jsonschema:"Only devices with exactly this tag, such as tag:web or web. Keeps peers that match. With user, keeps tagged devices that login registered."`
	User string `json:"user,omitempty" jsonschema:"Only untagged devices owned by exactly this login, such as alice@example.com. Tagged devices that login registered are left out unless tag is also set. Keeps peers that match."`
}

type timelineIn struct {
	Tailnet      string   `json:"tailnet,omitempty" jsonschema:"Tailnet id. Omit when one tailnet is configured, or when the id default is permitted. Required when several tailnets are configured and default is not permitted."`
	Start        string   `json:"start,omitempty" jsonschema:"Window start. RFC3339 such as 2026-01-02T15:04:05Z (a time without a zone is UTC), or relative to now such as now-2h, 2h ago, last 24h, or 7d. Defaults to one hour before end."`
	End          string   `json:"end,omitempty" jsonschema:"Window end, in the same forms as start (now, now-1h, RFC3339). Defaults to now. Future times are clamped to now. The window cannot exceed 7 days."`
	TrafficTypes []string `json:"trafficTypes,omitempty" jsonschema:"Traffic types to split by: virtual, subnet, exit, physical. Omitted means virtual, subnet, and exit. The TSFlow UI shows virtual and subnet by default. Physical is omitted unless this list contains physical."`
	Device       string   `json:"device" jsonschema:"Device id, hostname, name, or IP address. With scope=all, also an address or node id seen only in flows, such as a subnet host."`
	Scope        string   `json:"scope,omitempty" jsonschema:"Device view. mine applies the viewer's identity autoscope and is the default when autoscope is user or groups. all clears that filter and returns every device in the permitted tailnets. A tailnet outside the allowlist is still denied."`
}

type newConnectionsIn struct {
	Tailnet      string   `json:"tailnet,omitempty" jsonschema:"Tailnet id. Omit when one tailnet is configured, or when the id default is permitted. Required when several tailnets are configured and default is not permitted."`
	Start        string   `json:"start,omitempty" jsonschema:"Window start. RFC3339 such as 2026-01-02T15:04:05Z (a time without a zone is UTC), or relative to now such as now-2h, 2h ago, last 24h, or 7d. Defaults to one hour before end."`
	End          string   `json:"end,omitempty" jsonschema:"Window end, in the same forms as start (now, now-1h, RFC3339). Defaults to now. Future times are clamped to now. The window cannot exceed 7 days."`
	TrafficTypes []string `json:"trafficTypes,omitempty" jsonschema:"Traffic types to include: virtual, subnet, exit, physical. Omitted means virtual, subnet, and exit. The TSFlow UI shows virtual and subnet by default, so pass [virtual, subnet] to match its numbers. Physical transport is excluded unless this list contains physical. DERP relays are labeled DERP relay."`
	Lookback     string   `json:"lookback,omitempty" jsonschema:"How far before start a pair must be absent to count as new. A duration such as 24h, 3d, or 1w. Defaults to 24h and cannot exceed 7d. The UI New tab and the REST new-pairs route default to 7d, so pass 7d to match them."`
	Scope        string   `json:"scope,omitempty" jsonschema:"Device view. mine applies the viewer's identity autoscope and is the default when autoscope is user or groups. all clears that filter and returns every device in the permitted tailnets. A tailnet outside the allowlist is still denied."`
	Limit        int      `json:"limit,omitempty" jsonschema:"Maximum rows. Defaults to 20 and is clamped to 100."`
	Offset       int      `json:"offset,omitempty" jsonschema:"Rows to skip. Defaults to 0 and cannot exceed 1000."`

	Tag  string `json:"tag,omitempty" jsonschema:"Only devices with exactly this tag, such as tag:web or web. Keeps pairs where either end matches. With user, keeps tagged devices that login registered."`
	User string `json:"user,omitempty" jsonschema:"Only untagged devices owned by exactly this login, such as alice@example.com. Tagged devices that login registered are left out unless tag is also set. Keeps pairs where either end matches."`
}

type statsOverviewIn struct {
	Tailnet      string   `json:"tailnet,omitempty" jsonschema:"Tailnet id. Omit when one tailnet is configured, or when the id default is permitted. Required when several tailnets are configured and default is not permitted."`
	Start        string   `json:"start,omitempty" jsonschema:"Window start. RFC3339 such as 2026-01-02T15:04:05Z (a time without a zone is UTC), or relative to now such as now-2h, 2h ago, last 24h, or 7d. Defaults to one hour before end."`
	End          string   `json:"end,omitempty" jsonschema:"Window end, in the same forms as start (now, now-1h, RFC3339). Defaults to now. Future times are clamped to now. The window cannot exceed 7 days."`
	TrafficTypes []string `json:"trafficTypes,omitempty" jsonschema:"Traffic types to include: virtual, subnet, exit, physical. Omitted means virtual, subnet, and exit. The TSFlow UI shows virtual and subnet by default, so pass [virtual, subnet] to match its numbers. Physical bytes stay in physicalBytes. Protocol totals include physical only when this list contains physical."`
}

type deviceOut struct {
	ID        string   `json:"id"`
	Name      string   `json:"name,omitempty"`
	Hostname  string   `json:"hostname,omitempty"`
	User      string   `json:"user,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
	OS        string   `json:"os,omitempty"`
	Online    bool     `json:"online"`
	LastSeen  string   `json:"lastSeen,omitempty"`
	Tailnet   string   `json:"tailnet,omitempty" jsonschema:"The device's tailnet. Set only by an allTailnets search."`
}

type listTailnetsOut struct {
	Tailnets []handlers.TailnetSummary `json:"tailnets"`
}

type searchDevicesOut struct {
	Tailnet             string      `json:"tailnet"`
	Scope               string      `json:"scope"`
	Devices             []deviceOut `json:"devices"`
	Limit               int         `json:"limit"`
	Offset              int         `json:"offset"`
	Count               int         `json:"count"`
	HasMore             bool        `json:"hasMore"`
	Tailnets            []string    `json:"tailnets,omitempty" jsonschema:"Tailnets searched by an allTailnets search."`
	UnavailableTailnets []string    `json:"unavailableTailnets,omitempty" jsonschema:"Tailnets whose devices could not be listed. Their devices are missing from the result."`
}

type getDeviceOut struct {
	Tailnet string    `json:"tailnet"`
	Scope   string    `json:"scope"`
	Device  deviceOut `json:"device"`
}

type talkerOut struct {
	NodeID     string `json:"nodeId"`
	Name       string `json:"name"`
	TxBytes    int64  `json:"txBytes"`
	RxBytes    int64  `json:"rxBytes"`
	TotalBytes int64  `json:"totalBytes"`
	FlowCount  int64  `json:"flowCount"`
}

type pairOut struct {
	SrcNodeID  string `json:"srcNodeId"`
	SrcName    string `json:"srcName"`
	DstNodeID  string `json:"dstNodeId"`
	DstName    string `json:"dstName"`
	TxBytes    int64  `json:"txBytes"`
	RxBytes    int64  `json:"rxBytes"`
	TotalBytes int64  `json:"totalBytes"`
	FlowCount  int64  `json:"flowCount"`
}

type talkersOut struct {
	Tailnet      string      `json:"tailnet"`
	Start        time.Time   `json:"start"`
	End          time.Time   `json:"end"`
	TrafficTypes []string    `json:"trafficTypes,omitempty"`
	Sort         string      `json:"sort"`
	Limit        int         `json:"limit"`
	Offset       int         `json:"offset"`
	Count        int         `json:"count"`
	HasMore      bool        `json:"hasMore"`
	Truncated    bool        `json:"truncated,omitempty"`
	Scope        string      `json:"scope"`
	Talkers      []talkerOut `json:"talkers"`

	Port    int    `json:"port,omitempty" jsonschema:"The port filter applied. Bytes cover only this port; flowCount is an upper bound."`
	Warning string `json:"warning,omitempty" jsonschema:"Set when the result leaves out traffic the caller may expect."`
}

type pairsOut struct {
	Tailnet      string    `json:"tailnet"`
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	TrafficTypes []string  `json:"trafficTypes,omitempty"`
	Sort         string    `json:"sort"`
	Limit        int       `json:"limit"`
	Offset       int       `json:"offset"`
	Count        int       `json:"count"`
	HasMore      bool      `json:"hasMore"`
	Truncated    bool      `json:"truncated,omitempty"`
	Scope        string    `json:"scope"`
	Pairs        []pairOut `json:"pairs"`

	Port    int    `json:"port,omitempty" jsonschema:"The port filter applied. Bytes cover only this port; flowCount is an upper bound."`
	Warning string `json:"warning,omitempty" jsonschema:"Set when the result leaves out traffic the caller may expect."`
}

type protocolOut struct {
	Protocol int   `json:"protocol"`
	Bytes    int64 `json:"bytes"`
}

type portOut struct {
	Port  int   `json:"port"`
	Proto int   `json:"proto"`
	Bytes int64 `json:"bytes"`
}

type flowOut struct {
	SrcNodeID   string        `json:"srcNodeId"`
	SrcName     string        `json:"srcName"`
	DstNodeID   string        `json:"dstNodeId"`
	DstName     string        `json:"dstName"`
	TrafficType string        `json:"trafficType"`
	TxBytes     int64         `json:"txBytes"`
	RxBytes     int64         `json:"rxBytes"`
	FlowCount   int64         `json:"flowCount"`
	Protocols   []protocolOut `json:"protocols,omitempty"`
	Ports       []portOut     `json:"ports,omitempty"`

	PortsTruncated bool `json:"portsTruncated,omitempty" jsonschema:"True when ports leaves some ports out. Only the 20 busiest ports per pair are kept, so a missing port may still have carried traffic."`
}

type flowsOut struct {
	Tailnet      string    `json:"tailnet"`
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	TrafficTypes []string  `json:"trafficTypes,omitempty"`
	Count        int       `json:"count"`
	HasMore      bool      `json:"hasMore"`
	Scope        string    `json:"scope"`
	Flows        []flowOut `json:"flows"`

	Port int `json:"port,omitempty" jsonschema:"The port filter applied. Bytes cover only this port; flowCount is an upper bound."`
}

type peerOut struct {
	NodeID     string `json:"nodeId"`
	Name       string `json:"name"`
	TxBytes    int64  `json:"txBytes"`
	RxBytes    int64  `json:"rxBytes"`
	TotalBytes int64  `json:"totalBytes"`
	FlowCount  int64  `json:"flowCount"`
}

type peersOut struct {
	Tailnet      string    `json:"tailnet"`
	NodeID       string    `json:"nodeId"`
	Name         string    `json:"name"`
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	TrafficTypes []string  `json:"trafficTypes,omitempty"`
	Limit        int       `json:"limit"`
	Offset       int       `json:"offset"`
	Count        int       `json:"count"`
	HasMore      bool      `json:"hasMore"`
	Truncated    bool      `json:"truncated,omitempty"`
	Scope        string    `json:"scope"`
	Peers        []peerOut `json:"peers"`

	Port    int    `json:"port,omitempty" jsonschema:"The port filter applied. Bytes cover only this port; flowCount is an upper bound."`
	Warning string `json:"warning,omitempty" jsonschema:"Set when the result leaves out traffic the caller may expect."`
}

type timelineBucket struct {
	Time        time.Time        `json:"time"`
	TxBytes     int64            `json:"txBytes"`
	RxBytes     int64            `json:"rxBytes"`
	BytesByType map[string]int64 `json:"bytesByType"`
}

type timelineOut struct {
	Tailnet      string           `json:"tailnet"`
	NodeID       string           `json:"nodeId"`
	Name         string           `json:"name"`
	Start        time.Time        `json:"start"`
	End          time.Time        `json:"end"`
	TrafficTypes []string         `json:"trafficTypes"`
	Truncated    bool             `json:"truncated,omitempty"`
	Scope        string           `json:"scope"`
	Buckets      []timelineBucket `json:"buckets"`

	BucketSeconds int64 `json:"bucketSeconds" jsonschema:"Length of each returned bucket in seconds: usually 60 for windows up to 2 hours and 3600 otherwise. Data kept only per hour always comes in 3600-second buckets."`
}

type newPairOut struct {
	SrcNodeID string `json:"srcNodeId"`
	SrcName   string `json:"srcName"`
	DstNodeID string `json:"dstNodeId"`
	DstName   string `json:"dstName"`

	TxBytes    int64     `json:"txBytes"`
	RxBytes    int64     `json:"rxBytes"`
	TotalBytes int64     `json:"totalBytes"`
	FlowCount  int64     `json:"flowCount"`
	FirstSeen  time.Time `json:"firstSeen" jsonschema:"First minute in the window with traffic between the pair."`
}

type newConnectionsOut struct {
	Tailnet  string    `json:"tailnet"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Lookback string    `json:"lookback"`
	// Same coverage fields as the REST new-pairs route.
	LookbackStart    time.Time    `json:"lookbackStart"`
	DataStart        *time.Time   `json:"dataStart,omitempty" jsonschema:"Oldest stored minute for this tailnet. Absent when nothing is stored."`
	LookbackComplete bool         `json:"lookbackComplete" jsonschema:"False when stored data begins after lookbackStart or part of the lookback is not ingested yet. Pairs seen only in the missing time cannot be ruled out, so they may not really be new."`
	TrafficTypes     []string     `json:"trafficTypes,omitempty"`
	Limit            int          `json:"limit"`
	Offset           int          `json:"offset"`
	Count            int          `json:"count"`
	HasMore          bool         `json:"hasMore"`
	Scope            string       `json:"scope"`
	Pairs            []newPairOut `json:"pairs"`
	Truncated        bool         `json:"truncated,omitempty"`
}

type overviewBucket struct {
	Time            time.Time `json:"time"`
	TCPBytes        int64     `json:"tcpBytes"`
	UDPBytes        int64     `json:"udpBytes"`
	OtherProtoBytes int64     `json:"otherProtoBytes"`
	VirtualBytes    int64     `json:"virtualBytes"`
	ExitBytes       int64     `json:"exitBytes"`
	SubnetBytes     int64     `json:"subnetBytes"`
	PhysicalBytes   int64     `json:"physicalBytes"`
	TotalFlows      int64     `json:"totalFlows"`
	UniquePairs     int64     `json:"uniquePairs"`
}

type statsOverviewOut struct {
	Tailnet      string                `json:"tailnet"`
	Start        time.Time             `json:"start"`
	End          time.Time             `json:"end"`
	Source       string                `json:"source"`
	TrafficTypes []string              `json:"trafficTypes,omitempty"`
	Summary      handlers.StatsSummary `json:"summary"`
	Buckets      []overviewBucket      `json:"buckets"`
}

func (s *Service) addTools(server *mcp.Server, v Viewer) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_tailnets",
		Description: "List tailnets this viewer may query. Each row has an id, display name, and poller status. Credentials are omitted. Access control limits the list to granted tailnets.",
		Annotations: readOnly("List tailnets"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listTailnetsIn) (*mcp.CallToolResult, listTailnetsOut, error) {
		out, err := s.listTailnets(v, in)
		return nil, out, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "whoami",
		Description: "Who the tools run as: login, groups, permitted tailnets, and the autoscope that decides what scope=mine (the default when autoscope is on) keeps. Call this to learn whose devices mine means.",
		Annotations: readOnly("Who am I"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ whoamiIn) (*mcp.CallToolResult, whoamiOut, error) {
		return nil, whoami(v), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_devices",
		Description: "Search devices by name, hostname, IP address, tag, or user login. An empty query lists devices. allTailnets=true searches every tailnet the viewer may query. Results stay inside the viewer's tailnet allowlist. scope defaults to the viewer's autoscope (mine) and scope=all clears that filter, matching the UI.",
		InputSchema: searchDevicesInSchema,
		Annotations: readOnly("Search devices"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in searchDevicesIn) (*mcp.CallToolResult, searchDevicesOut, error) {
		out, err := s.searchDevices(ctx, v, in)
		return nil, out, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_device",
		Description: "Get one device by id, hostname, name, or IP, including tags and owner. scope defaults to the viewer's autoscope. scope=all returns any device in a permitted tailnet. A tailnet outside the allowlist is denied.",
		InputSchema: getDeviceInSchema,
		Annotations: readOnly("Get device"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getDeviceIn) (*mcp.CallToolResult, getDeviceOut, error) {
		out, err := s.getDevice(ctx, v, in)
		return nil, out, err
	})
	addWindowedTool(s, v, server, &mcp.Tool{
		Name:        "top_talkers",
		Description: "Rank devices by traffic over a window using stored rollups. Filter by port, tag or user. Physical transport is excluded unless trafficTypes includes physical. A DERP relay is labeled DERP relay. scope defaults to the viewer's autoscope; scope=all includes every device in the permitted tailnet. A scoped view leaves out the internet stand-in and DERP relays, whose totals cover every device. The default window is the last hour and the default limit is 20.",
		InputSchema: rankedInSchema,
		Annotations: readOnly("Top talkers"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in rankedIn) (*mcp.CallToolResult, talkersOut, error) {
		out, err := s.topTalkers(ctx, v, in)
		return nil, out, err
	})
	addWindowedTool(s, v, server, &mcp.Tool{
		Name:        "top_pairs",
		Description: "Rank device pairs by traffic over a window using stored rollups. Filter by port, tag or user, for example to find who used port 22. Physical transport is excluded unless trafficTypes includes physical. DERP relays are labeled DERP relay. scope defaults to the viewer's autoscope and hides pairs touching other devices; scope=all clears that filter. Tailnet allowlists still apply. The default window is the last hour and the default limit is 20. Pairs are unordered: src and dst are sorted by node id, not who started the connection.",
		InputSchema: rankedInSchema,
		Annotations: readOnly("Top pairs"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in rankedIn) (*mcp.CallToolResult, pairsOut, error) {
		out, err := s.topPairs(ctx, v, in)
		return nil, out, err
	})
	addWindowedTool(s, v, server, &mcp.Tool{
		Name:        "flows_between",
		Description: "Summarize stored traffic between two endpoints, each a device id, hostname, name, IP, or CIDR. Returns bytes, flow counts, protocols, and destination ports for both directions. portsTruncated marks a flow whose port list is incomplete. An unknown hostname is an error. Filter by port, tag or user. Physical transport is excluded unless requested. scope defaults to the viewer's autoscope; scope=all allows any device in a permitted tailnet.",
		InputSchema: flowsBetweenInSchema,
		Annotations: readOnly("Flows between endpoints"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in flowsBetweenIn) (*mcp.CallToolResult, flowsOut, error) {
		out, err := s.flowsBetween(ctx, v, in)
		return nil, out, err
	})
	addWindowedTool(s, v, server, &mcp.Tool{
		Name:        "device_peers",
		Description: "List the busiest peers of one device over a window, using stored rollups. Filter peers by port, tag or user. device can also be a subnet or other address returned by top_talkers. Physical transport is excluded unless trafficTypes includes physical. scope defaults to the viewer's autoscope and omits other devices; scope=all clears that filter.",
		InputSchema: deviceInSchema,
		Annotations: readOnly("Device peers"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deviceIn) (*mcp.CallToolResult, peersOut, error) {
		out, err := s.devicePeers(ctx, v, in)
		return nil, out, err
	})
	addWindowedTool(s, v, server, &mcp.Tool{
		Name:        "device_timeline",
		Description: "Bytes over time for one device, or an address seen only in flows, split by traffic type. The default series are virtual, subnet, and exit. Physical transport is included only when requested. scope defaults to the viewer's autoscope; scope=all selects any device in a permitted tailnet. Buckets are one minute for windows up to 2 hours and one hour beyond that.",
		InputSchema: timelineInSchema,
		Annotations: readOnly("Device timeline"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in timelineIn) (*mcp.CallToolResult, timelineOut, error) {
		out, err := s.deviceTimeline(ctx, v, in)
		return nil, out, err
	})
	addWindowedTool(s, v, server, &mcp.Tool{
		Name:        "new_connections",
		Description: "List pairs first seen in the window: present in the window and absent from the preceding lookback. Each pair has its bytes, flow count and firstSeen time; newest first, then busiest. Filter by tag or user. A device talking to itself is left out. Physical pairs are excluded unless requested. DERP relays are labeled DERP relay. scope defaults to the viewer's autoscope; scope=all includes every pair in the permitted tailnet. Results come from stored rollups. lookbackComplete is false when stored data starts after the lookback begins or part of the lookback is not ingested yet, so a pair listed as new may simply predate the data. Pairs are unordered: src and dst are sorted by node id, not who started the connection.",
		InputSchema: newConnectionsInSchema,
		Annotations: readOnly("New connections"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in newConnectionsIn) (*mcp.CallToolResult, newConnectionsOut, error) {
		out, err := s.newConnections(ctx, v, in)
		return nil, out, err
	})
	addWindowedTool(s, v, server, &mcp.Tool{
		Name:        "stats_overview",
		Description: "Network-wide totals for a window: protocol bytes, traffic-type bytes, flows, distinct pairs, and active nodes. This matches the stats overview route. physicalBytes is kept separate. Protocol totals include physical traffic only when trafficTypes requests it. DERP region numbers are not counted as service ports.",
		InputSchema: statsOverviewInSchema,
		Annotations: readOnly("Stats overview"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in statsOverviewIn) (*mcp.CallToolResult, statsOverviewOut, error) {
		out, err := s.statsOverview(ctx, v, in)
		return nil, out, err
	})
	s.addAuditTools(server, v)
}
