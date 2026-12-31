package services

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"
)

// The Traffic page waits for services and records before it loads flows.
// The timeout is shorter than the graph builder's own.
var (
	namesLookupTimeout = 8 * time.Second
	namesCacheTTL      = time.Minute
)

type namesCache struct {
	mu       sync.Mutex
	at       time.Time
	services map[string]VIPServiceInfo
	records  map[string]StaticRecordInfo
	loading  chan struct{}
}

// ServicesAndRecords returns VIP services and static records, refreshed at
// most once a minute. Only the first call waits; later calls get the last
// answer while a refresh runs. A lookup that fails for a passing reason
// keeps the previous answer. The maps must not be modified. The error is
// only ever ctx's.
func (ts *TailscaleService) ServicesAndRecords(ctx context.Context) (map[string]VIPServiceInfo, map[string]StaticRecordInfo, error) {
	c := &ts.names
	c.mu.Lock()
	if c.at.IsZero() || time.Since(c.at) >= namesCacheTTL {
		if c.loading == nil {
			c.loading = make(chan struct{})
			// Detached, so one caller leaving does not fail the others.
			go ts.loadNames(context.WithoutCancel(ctx), c.loading)
		}
		if c.at.IsZero() {
			loading := c.loading
			c.mu.Unlock()
			select {
			case <-loading:
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
			c.mu.Lock()
		}
	}
	defer c.mu.Unlock()
	return c.services, c.records, nil
}

// lookupUnavailable reports an answer that means the tailnet or credential
// has no such data, as opposed to a passing failure.
func lookupUnavailable(err error) bool {
	for _, status := range []string{"status 400", "status 401", "status 403", "status 404"} {
		if strings.HasPrefix(err.Error(), status) {
			return true
		}
	}
	return false
}

func keepNames[V any](what string, prev, next map[string]V, err error) map[string]V {
	if err != nil {
		next = nil
		if !lookupUnavailable(err) {
			log.Printf("WARNING %s failed: %v", what, err)
			next = prev
		}
	}
	if next == nil {
		return map[string]V{}
	}
	return next
}

func (ts *TailscaleService) loadNames(ctx context.Context, done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, namesLookupTimeout)
	defer cancel()
	var (
		wg                  sync.WaitGroup
		services            map[string]VIPServiceInfo
		records             map[string]StaticRecordInfo
		servicesErr, recErr error
	)
	wg.Go(func() { services, servicesErr = ts.GetVIPServices(ctx) })
	wg.Go(func() { records, recErr = ts.GetStaticRecords(ctx) })
	wg.Wait()

	c := &ts.names
	c.mu.Lock()
	defer c.mu.Unlock()
	c.services = keepNames("GetVIPServices", c.services, services, servicesErr)
	c.records = keepNames("GetStaticRecords", c.records, records, recErr)
	c.at, c.loading = time.Now(), nil
	close(done)
}
