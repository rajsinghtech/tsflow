package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/utils"
	tailscale "tailscale.com/client/tailscale/v2"
	"tailscale.com/wif"
)

type TailscaleService struct {
	apiKey   string
	tailnet  string
	baseURL  string
	client   *http.Client
	useOAuth bool
	tsClient *tailscale.Client
}

// HasCredentials reports whether this service can make authenticated
// requests to the Tailscale API. Object-store-only deployments intentionally
// construct the service so handlers can share the same dependency, but they
// do not need (or have) API credentials.
func (ts *TailscaleService) HasCredentials() bool {
	return ts != nil && (ts.apiKey != "" || ts.tsClient != nil)
}

type Device struct {
	ID     string `json:"id"`
	NodeID string `json:"nodeId,omitempty"`
	// LegacyID is the numeric Tailscale id when ID is the stable nodeId.
	// It is not part of the device JSON tsflow serves.
	LegacyID                  string   `json:"-"`
	Name                      string   `json:"name"`
	Hostname                  string   `json:"hostname"`
	User                      string   `json:"user"`
	OS                        string   `json:"os"`
	Addresses                 []string `json:"addresses"`
	Online                    bool     `json:"online"`
	ConnectedToControl        bool     `json:"connectedToControl"`
	LastSeen                  string   `json:"lastSeen"`
	Authorized                bool     `json:"authorized"`
	KeyExpiryDisabled         bool     `json:"keyExpiryDisabled"`
	Created                   string   `json:"created"`
	MachineKey                string   `json:"machineKey"`
	NodeKey                   string   `json:"nodeKey"`
	ClientVersion             string   `json:"clientVersion"`
	UpdateAvailable           bool     `json:"updateAvailable"`
	BlocksIncomingConnections bool     `json:"blocksIncomingConnections"`
	EnabledRoutes             []string `json:"enabledRoutes"`
	AdvertisedRoutes          []string `json:"advertisedRoutes"`
	Tags                      []string `json:"tags"`
	// IsExternal marks a device shared in from another tailnet.
	IsExternal bool `json:"isExternal"`
}

type DevicesResponse struct {
	Devices []Device `json:"devices"`
}

func NewTailscaleService(cfg *config.Config) *TailscaleService {
	baseURL := strings.TrimRight(cfg.TailscaleAPIURL, "/")
	parsedBaseURL, _ := url.Parse(baseURL)
	ts := &TailscaleService{
		tailnet: cfg.TailscaleTailnet,
		baseURL: baseURL,
	}

	if strings.EqualFold(strings.TrimSpace(cfg.TailscaleAuth), config.TailscaleAuthWIF) {
		ts.configureWorkloadIdentity(cfg, parsedBaseURL)
		return ts
	}

	if cfg.TailscaleOAuthClientID != "" && cfg.TailscaleOAuthClientSecret != "" {
		// Use the Tailscale client's built-in OAuth support
		oauthConfig := tailscale.OAuthConfig{
			ClientID:     cfg.TailscaleOAuthClientID,
			ClientSecret: cfg.TailscaleOAuthClientSecret,
			Scopes:       cfg.TailscaleOAuthScopes,
			BaseURL:      baseURL,
		}

		ts.tsClient = &tailscale.Client{
			BaseURL: parsedBaseURL,
			HTTP:    oauthConfig.HTTPClient(),
			Tailnet: cfg.TailscaleTailnet,
		}
		ts.client = oauthConfig.HTTPClient()
		ts.useOAuth = true
	} else if cfg.TailscaleAPIKey != "" {
		ts.apiKey = cfg.TailscaleAPIKey
		ts.client = &http.Client{
			Timeout: 30 * time.Minute, // Much longer timeout for large requests
		}
		ts.tsClient = &tailscale.Client{
			BaseURL: parsedBaseURL,
			APIKey:  cfg.TailscaleAPIKey,
			Tailnet: cfg.TailscaleTailnet,
		}
		ts.useOAuth = false
	} else {
		ts.client = &http.Client{
			Timeout: 30 * time.Minute, // Much longer timeout for large requests
		}
	}

	return ts
}

// configureWorkloadIdentity exchanges an OIDC token for a Tailscale API token.
// useOAuth means the HTTP transport adds the bearer token, which is also how
// the OAuth client credentials path works. The token source is per service,
// so each tailnet caches its own token.
func (ts *TailscaleService) configureWorkloadIdentity(cfg *config.Config, baseURL *url.URL) {
	authed := wifHTTPClient(ts.baseURL, cfg)
	ts.client = authed
	ts.tsClient = &tailscale.Client{
		BaseURL: baseURL,
		HTTP:    authed,
		Tailnet: cfg.TailscaleTailnet,
	}
	ts.useOAuth = true
}

// tailscaleIDTokenFunc returns the JWT for one tailnet. The Tailscale client
// caches the JWT until exp and caches the exchanged API token until expires_in,
// so this function does not run on every request.
func tailscaleIDTokenFunc(cfg *config.Config) func() (string, error) {
	file := strings.TrimSpace(cfg.TailscaleWIFIDTokenFile)
	token := strings.TrimSpace(cfg.TailscaleWIFIDToken)
	audience := strings.TrimSpace(cfg.TailscaleWIFAudience)
	return func() (string, error) {
		switch {
		case file != "":
			body, err := os.ReadFile(file)
			if err != nil {
				return "", fmt.Errorf("read tailscale workload identity token: %w", err)
			}
			value := strings.TrimSpace(string(body))
			if value == "" {
				return "", fmt.Errorf("tailscale workload identity token file %s is empty", file)
			}
			return value, nil
		case token != "":
			return token, nil
		case audience != "":
			idToken, err := wif.ObtainProviderToken(context.Background(), audience)
			if err != nil {
				return "", fmt.Errorf("tailscale workload identity audience: %w", err)
			}
			return idToken, nil
		default:
			return "", fmt.Errorf("tailscale workload identity has no ID token")
		}
	}
}

func (ts *TailscaleService) makeRequest(ctx context.Context, endpoint string) ([]byte, error) {
	return ts.makeRequestWithRetry(ctx, endpoint, 3, 1*time.Second)
}

func (ts *TailscaleService) makeRequestWithRetry(ctx context.Context, endpoint string, maxRetries int, initialDelay time.Duration) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var lastErr error
	delay := initialDelay

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}

			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			delay *= 2
		}

		body, err := ts.doRequest(ctx, endpoint)
		if err == nil {
			return body, nil
		}

		lastErr = err

		if !ts.isRetryableError(err) {
			return nil, err
		}

		if attempt < maxRetries {
			log.Printf("Request failed (attempt %d/%d), retrying in %v: %v", attempt+1, maxRetries+1, delay, err)
		}
	}

	return nil, fmt.Errorf("request failed after %d attempts: %w", maxRetries+1, lastErr)
}

func (ts *TailscaleService) doRequest(ctx context.Context, endpoint string) ([]byte, error) {
	url := fmt.Sprintf("%s/api/v2%s", ts.baseURL, endpoint)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	if !ts.useOAuth && ts.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+ts.apiKey)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := ts.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, utils.HTTPError(resp.StatusCode, string(body))
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	return body, nil
}

func (ts *TailscaleService) isRetryableError(err error) bool {
	if errors.Is(err, errTailnetUnavailable) {
		return false
	}
	return utils.IsRetryable(err)
}

func (ts *TailscaleService) GetDevices() (*DevicesResponse, error) {
	return ts.GetDevicesWithContext(context.Background())
}

// GetDevicesWithContext allows background pollers and HTTP handlers to cancel
// an in-flight device refresh during shutdown or request cancellation.
func (ts *TailscaleService) GetDevicesWithContext(parent context.Context) (*DevicesResponse, error) {
	if parent == nil {
		parent = context.Background()
	}
	if ts.tsClient != nil {
		ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
		defer cancel()

		devices, err := ts.tsClient.Devices().List(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get devices from tailscale client: %w", err)
		}

		// Convert tailscale client devices to our format
		var ourDevices []Device
		for _, device := range devices {
			lastSeen := ""
			var seenAt time.Time
			if device.LastSeen != nil {
				seenAt = device.LastSeen.Time
				if !seenAt.IsZero() {
					lastSeen = seenAt.Format(time.RFC3339)
				}
			}
			created := ""
			if !device.Created.Time.IsZero() {
				created = device.Created.Time.Format(time.RFC3339)
			}
			canonical, legacy := preferStableDeviceID(device.ID, device.NodeID)
			nodeID := device.NodeID
			if nodeID == "" && isStableNodeID(canonical) {
				nodeID = canonical
			}
			ourDevices = append(ourDevices, Device{
				ID:                        canonical,
				NodeID:                    nodeID,
				LegacyID:                  legacy,
				Name:                      device.Name,
				Hostname:                  device.Hostname,
				User:                      device.User,
				OS:                        device.OS,
				Addresses:                 device.Addresses,
				Online:                    deviceIsOnline(device.ConnectedToControl, seenAt, time.Now()),
				ConnectedToControl:        device.ConnectedToControl,
				LastSeen:                  lastSeen,
				Authorized:                device.Authorized,
				KeyExpiryDisabled:         device.KeyExpiryDisabled,
				Created:                   created,
				MachineKey:                device.MachineKey,
				NodeKey:                   device.NodeKey,
				ClientVersion:             device.ClientVersion,
				UpdateAvailable:           device.UpdateAvailable,
				BlocksIncomingConnections: device.BlocksIncomingConnections,
				EnabledRoutes:             device.EnabledRoutes,
				AdvertisedRoutes:          device.AdvertisedRoutes,
				Tags:                      device.Tags,
				IsExternal:                device.IsExternal,
			})
		}

		return &DevicesResponse{Devices: withEmptyLists(ourDevices)}, nil
	}

	// Fallback to old implementation
	endpoint := fmt.Sprintf("/tailnet/%s/devices", url.PathEscape(ts.tailnet))

	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()

	body, err := ts.makeRequest(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	var response DevicesResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("failed to unmarshal devices response: %w", err)
	}
	for i := range response.Devices {
		device := &response.Devices[i]
		stableID := device.NodeID
		canonical, legacy := preferStableDeviceID(device.ID, stableID)
		device.ID = canonical
		device.LegacyID = legacy
		if stableID == "" && isStableNodeID(canonical) {
			stableID = canonical
		}
		device.NodeID = stableID
		seenAt, _ := time.Parse(time.RFC3339, device.LastSeen)
		device.Online = deviceIsOnline(device.ConnectedToControl, seenAt, time.Now())
	}
	response.Devices = withEmptyLists(response.Devices)

	return &response, nil
}

// withEmptyLists replaces nil list fields, and a nil device list, with empty
// lists. The UI types them as arrays, and a JSON null for one device with no
// addresses stopped the traffic graph from loading.
func withEmptyLists(devices []Device) []Device {
	if devices == nil {
		devices = []Device{}
	}
	for i := range devices {
		d := &devices[i]
		for _, list := range []*[]string{&d.Addresses, &d.EnabledRoutes, &d.AdvertisedRoutes, &d.Tags} {
			if *list == nil {
				*list = []string{}
			}
		}
	}
	return devices
}

func (ts *TailscaleService) GetUsers() ([]byte, error) {
	return ts.GetUsersWithContext(context.Background())
}

// GetUsersWithContext allows HTTP handlers to cancel an in-flight request
// when the client disconnects or the server is shutting down.
func (ts *TailscaleService) GetUsersWithContext(parent context.Context) ([]byte, error) {
	return ts.getUsers(parent, "")
}

// GetAllUsersWithContext lists shared users as well as members. Without a
// type the API returns members only.
func (ts *TailscaleService) GetAllUsersWithContext(parent context.Context) ([]byte, error) {
	return ts.getUsers(parent, "?type=all")
}

func (ts *TailscaleService) getUsers(parent context.Context, query string) ([]byte, error) {
	if parent == nil {
		parent = context.Background()
	}
	endpoint := fmt.Sprintf("/tailnet/%s/users%s", url.PathEscape(ts.tailnet), query)

	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()

	return ts.makeRequest(ctx, endpoint)
}

func (ts *TailscaleService) GetPolicy() ([]byte, error) {
	return ts.GetPolicyWithContext(context.Background())
}

// GetPolicyWithContext allows HTTP handlers to cancel an in-flight request.
func (ts *TailscaleService) GetPolicyWithContext(parent context.Context) ([]byte, error) {
	if parent == nil {
		parent = context.Background()
	}
	endpoint := fmt.Sprintf("/tailnet/%s/acl", url.PathEscape(ts.tailnet))

	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()

	return ts.makeRequest(ctx, endpoint)
}

func (ts *TailscaleService) GetNetworkLogs(start, end string) (any, error) {
	return ts.getNetworkLogsWithContext(context.Background(), start, end)
}

// GetNetworkLogsWithContext is the request-cancellable variant used by HTTP
// handlers. The legacy GetNetworkLogs method remains available to the poller.
func (ts *TailscaleService) GetNetworkLogsWithContext(ctx context.Context, start, end string) (any, error) {
	return ts.getNetworkLogsWithContext(ctx, start, end)
}

func (ts *TailscaleService) getNetworkLogsWithContext(parent context.Context, start, end string) (any, error) {
	if parent == nil {
		parent = context.Background()
	}

	startTime, err := time.Parse(time.RFC3339, start)
	if err != nil {
		return nil, fmt.Errorf("invalid start time: %w", err)
	}

	endTime, err := time.Parse(time.RFC3339, end)
	if err != nil {
		return nil, fmt.Errorf("invalid end time: %w", err)
	}
	if !endTime.After(startTime) {
		return nil, fmt.Errorf("end time must be after start time")
	}

	timeoutDuration := 10 * time.Minute
	if endTime.Sub(startTime) > 7*24*time.Hour {
		timeoutDuration = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeoutDuration)
	defer cancel()

	if ts.tsClient != nil {
		var logs []tailscale.NetworkFlowLog

		err = ts.tsClient.Logging().GetNetworkFlowLogs(ctx, tailscale.NetworkFlowLogsRequest{
			Start: startTime,
			End:   endTime,
		}, func(log tailscale.NetworkFlowLog) error {
			logs = append(logs, log)
			return nil
		})

		if err != nil {
			return nil, fmt.Errorf("failed to fetch network logs from tailscale client: %w", err)
		}

		return map[string]any{
			"logs": logs,
		}, nil
	}

	// Fallback to old implementation
	endpoint := fmt.Sprintf("/tailnet/%s/logging/network?start=%s&end=%s",
		url.PathEscape(ts.tailnet), url.QueryEscape(start), url.QueryEscape(end))

	body, err := ts.makeRequest(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch network logs: %w", err)
	}

	var response any
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("failed to unmarshal network logs response: %w", err)
	}

	// Ensure consistent response format
	if responseMap, ok := response.(map[string]any); ok {
		if logs, exists := responseMap["logs"]; exists {
			return map[string]any{
				"logs": logs,
			}, nil
		}
	}
	return map[string]any{
		"logs": response,
	}, nil
}

// GetNetworkLogsChunked retrieves network logs in chunks for large time ranges
func (ts *TailscaleService) GetNetworkLogsChunked(start, end string, chunkSize time.Duration) ([]any, error) {
	startTime, err := time.Parse(time.RFC3339, start)
	if err != nil {
		return nil, fmt.Errorf("invalid start time: %w", err)
	}

	endTime, err := time.Parse(time.RFC3339, end)
	if err != nil {
		return nil, fmt.Errorf("invalid end time: %w", err)
	}
	if !endTime.After(startTime) {
		return nil, fmt.Errorf("end time must be after start time")
	}
	if chunkSize <= 0 {
		return nil, fmt.Errorf("chunk size must be positive")
	}

	// If the time range is small enough, use the regular method
	if endTime.Sub(startTime) <= chunkSize {
		result, err := ts.GetNetworkLogs(start, end)
		if err != nil {
			return nil, err
		}
		return []any{result}, nil
	}

	// Split the time range into chunks
	var allLogs []any
	currentStart := startTime

	for currentStart.Before(endTime) {
		currentEnd := currentStart.Add(chunkSize)
		if currentEnd.After(endTime) {
			currentEnd = endTime
		}

		// Fetch logs for this chunk
		logs, err := ts.getNetworkLogsWithContext(context.Background(),
			currentStart.Format(time.RFC3339),
			currentEnd.Format(time.RFC3339),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch chunk (%s to %s): %w",
				currentStart.Format(time.RFC3339), currentEnd.Format(time.RFC3339), err)
		} else if logs != nil {
			allLogs = append(allLogs, logs)
		}

		currentStart = currentEnd
	}

	return allLogs, nil
}

// GetNetworkLogsChunkedParallel retrieves network logs in parallel chunks for large time ranges
func (ts *TailscaleService) GetNetworkLogsChunkedParallel(start, end string, chunkSize time.Duration, maxConcurrency int) ([]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return ts.GetNetworkLogsChunkedParallelWithContext(ctx, start, end, chunkSize, maxConcurrency)
}

// GetNetworkLogsChunkedParallelWithContext retrieves network logs in parallel chunks with context support
func (ts *TailscaleService) GetNetworkLogsChunkedParallelWithContext(ctx context.Context, start, end string, chunkSize time.Duration, maxConcurrency int) ([]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	startTime, err := time.Parse(time.RFC3339, start)
	if err != nil {
		return nil, fmt.Errorf("invalid start time: %w", err)
	}

	endTime, err := time.Parse(time.RFC3339, end)
	if err != nil {
		return nil, fmt.Errorf("invalid end time: %w", err)
	}
	if !endTime.After(startTime) {
		return nil, fmt.Errorf("end time must be after start time")
	}
	if chunkSize <= 0 {
		return nil, fmt.Errorf("chunk size must be positive")
	}
	if maxConcurrency <= 0 {
		return nil, fmt.Errorf("max concurrency must be positive")
	}

	// Calculate chunks
	var chunks []struct{ start, end time.Time }
	currentStart := startTime

	for currentStart.Before(endTime) {
		currentEnd := currentStart.Add(chunkSize)
		if currentEnd.After(endTime) {
			currentEnd = endTime
		}
		chunks = append(chunks, struct{ start, end time.Time }{currentStart, currentEnd})
		currentStart = currentEnd
	}

	// If only one chunk, use regular method
	if len(chunks) <= 1 {
		result, err := ts.getNetworkLogsWithContext(ctx, start, end)
		if err != nil {
			return nil, err
		}
		return []any{result}, nil
	}

	// Channel for collecting results - buffered to prevent goroutine leaks
	type result struct {
		index int
		logs  any
		err   error
	}
	resultsChan := make(chan result, len(chunks))

	// Semaphore for concurrency control
	semaphore := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup

	// Launch parallel requests
	for i, chunk := range chunks {
		wg.Add(1)
		go func(index int, chunkStart, chunkEnd time.Time) {
			defer wg.Done()

			// Recover from panics
			defer func() {
				if r := recover(); r != nil {
					resultsChan <- result{
						index: index,
						logs:  nil,
						err:   fmt.Errorf("panic recovered: %v", r),
					}
				}
			}()

			// Check context before proceeding
			select {
			case <-ctx.Done():
				resultsChan <- result{
					index: index,
					logs:  nil,
					err:   ctx.Err(),
				}
				return
			default:
			}

			// Acquire semaphore
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				resultsChan <- result{
					index: index,
					logs:  nil,
					err:   ctx.Err(),
				}
				return
			}

			logs, err := ts.getNetworkLogsWithContext(ctx,
				chunkStart.Format(time.RFC3339),
				chunkEnd.Format(time.RFC3339),
			)

			resultsChan <- result{
				index: index,
				logs:  logs,
				err:   err,
			}
		}(i, chunk.start, chunk.end)
	}

	// Close results channel when all goroutines complete
	go func() {
		defer close(resultsChan)
		wg.Wait()
	}()

	// Collect results
	results := make([]any, len(chunks))
	chunkErrors := make([]error, len(chunks))
	var hasError bool

	for res := range resultsChan {
		// Bounds check to prevent slice access panic
		if res.index < 0 || res.index >= len(results) {
			log.Printf("Warning: invalid result index %d, skipping", res.index)
			continue
		}

		if res.err != nil {
			log.Printf("Error fetching chunk %d: %v", res.index, res.err)
			hasError = true
			chunkErrors[res.index] = res.err
			// Store nil for failed chunks so the result can still be drained
			// before returning the first indexed error below.
			results[res.index] = nil
		} else {
			results[res.index] = res.logs
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Filter out nil results and maintain order
	var allLogs []any
	failedChunks := 0
	for _, logs := range results {
		if logs != nil {
			allLogs = append(allLogs, logs)
		} else {
			failedChunks++
		}
	}

	if hasError {
		for index, chunkErr := range chunkErrors {
			if chunkErr != nil {
				return nil, fmt.Errorf("failed to fetch chunk %d/%d: %w", index+1, len(chunks), chunkErr)
			}
		}
		return nil, fmt.Errorf("failed to fetch %d/%d chunks", failedChunks, len(chunks))
	}

	return allLogs, nil
}

// GetNetworkMap retrieves the network map (simplified version)
func (ts *TailscaleService) GetNetworkMap() (map[string]any, error) {
	return ts.GetNetworkMapWithContext(context.Background())
}

// GetNetworkMapWithContext retrieves the network map using the caller's
// context for cancellation.
func (ts *TailscaleService) GetNetworkMapWithContext(ctx context.Context) (map[string]any, error) {
	// Get devices as the basis for network map
	devices, err := ts.GetDevicesWithContext(ctx)
	if err != nil {
		return nil, err
	}

	// Create a simplified network map
	networkMap := map[string]any{
		"tailnet":       ts.tailnet,
		"devices":       devices.Devices,
		"total_devices": len(devices.Devices),
		"online_devices": func() int {
			count := 0
			for _, device := range devices.Devices {
				if device.Online {
					count++
				}
			}
			return count
		}(),
	}

	return networkMap, nil
}

// GetDeviceFlows retrieves flow data for a specific device
func (ts *TailscaleService) GetDeviceFlows(deviceID string) (map[string]any, error) {
	return nil, fmt.Errorf("device flows API not implemented: Tailscale does not expose per-device flow data")
}

// GetDNSNameservers retrieves DNS config for the tailnet
func (ts *TailscaleService) GetDNSNameservers() (map[string]any, error) {
	return ts.GetDNSNameserversWithContext(context.Background())
}

// GetDNSNameserversWithContext allows HTTP handlers to cancel both DNS API
// requests when the client disconnects or the server is shutting down.
func (ts *TailscaleService) GetDNSNameserversWithContext(parent context.Context) (map[string]any, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()

	// Get nameservers
	nameserversBody, err := ts.makeRequest(ctx, fmt.Sprintf("/tailnet/%s/dns/nameservers", url.PathEscape(ts.tailnet)))
	if err != nil {
		return nil, err
	}

	var result map[string]any
	if err := json.Unmarshal(nameserversBody, &result); err != nil {
		return nil, err
	}

	// Get preferences
	prefsBody, err := ts.makeRequest(ctx, fmt.Sprintf("/tailnet/%s/dns/preferences", url.PathEscape(ts.tailnet)))
	if err == nil {
		var prefs map[string]any
		if json.Unmarshal(prefsBody, &prefs) == nil {
			result["magicDNS"] = prefs["magicDNS"]
			if domains, ok := prefs["searchDomains"]; ok {
				result["domains"] = domains
			}
		}
	} else if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Default values
	if result["magicDNS"] == nil {
		result["magicDNS"] = false
	}
	if result["domains"] == nil {
		result["domains"] = []string{}
	}

	// Show MagicDNS resolver when enabled
	dns, _ := result["dns"].([]any)
	magicDNSEnabled, _ := result["magicDNS"].(bool)
	if len(dns) == 0 && magicDNSEnabled {
		result["dns"] = []string{"100.100.100.100"}
	}

	return result, nil
}

// VIPServiceInfo represents a VIP service from the Tailscale API
type VIPServiceInfo struct {
	Name  string   `json:"name"`
	Addrs []string `json:"addrs"`
	Tags  []string `json:"tags,omitempty"`
}

// StaticRecordInfo represents a static DNS record
type StaticRecordInfo struct {
	Addrs   []string `json:"addrs"`
	Comment string   `json:"comment,omitempty"`
}

// GetVIPServices fetches all VIP services (virtual IP services) for the tailnet
func (ts *TailscaleService) GetVIPServices(ctx context.Context) (map[string]VIPServiceInfo, error) {
	endpoint := fmt.Sprintf("/tailnet/%s/services", url.PathEscape(ts.tailnet))

	body, err := ts.makeRequest(ctx, endpoint)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		// VIP services might not be available for all tailnets
		// Return empty map instead of error for graceful degradation
		return make(map[string]VIPServiceInfo), nil
	}

	var response struct {
		VIPServices []VIPServiceInfo `json:"vipServices"`
	}

	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("failed to parse VIP services: %w", err)
	}

	// Convert to map keyed by service name for easy lookup
	services := make(map[string]VIPServiceInfo)
	for _, svc := range response.VIPServices {
		services[svc.Name] = svc
	}

	return services, nil
}

// GetStaticRecords fetches all static DNS records for the tailnet
func (ts *TailscaleService) GetStaticRecords(ctx context.Context) (map[string]StaticRecordInfo, error) {
	endpoint := fmt.Sprintf("/tailnet/%s/static-records", url.PathEscape(ts.tailnet))

	body, err := ts.makeRequest(ctx, endpoint)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		// Static records might not be available for all tailnets
		// Return empty map instead of error for graceful degradation
		return make(map[string]StaticRecordInfo), nil
	}

	var response struct {
		Records map[string]StaticRecordInfo `json:"records"`
	}

	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("failed to parse static records: %w", err)
	}

	return response.Records, nil
}

// GetConfigurationAuditLogs returns the raw configuration audit log
// response for [start, end]. It needs the logs:configuration:read scope.
// The API has no paging, so callers should keep windows short (a day).
func (ts *TailscaleService) GetConfigurationAuditLogs(ctx context.Context, start, end time.Time) ([]byte, error) {
	if ts == nil {
		return nil, fmt.Errorf("tailscale service is not configured")
	}
	endpoint := fmt.Sprintf("/tailnet/%s/logging/configuration?start=%s&end=%s",
		url.PathEscape(ts.tailnet),
		url.QueryEscape(start.UTC().Format(time.RFC3339Nano)),
		url.QueryEscape(end.UTC().Format(time.RFC3339Nano)))
	return ts.makeRequest(ctx, endpoint)
}
