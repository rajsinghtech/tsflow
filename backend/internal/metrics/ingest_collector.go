package metrics

import (
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

var (
	backlogAgeDesc = prometheus.NewDesc(namespace+"_poller_backlog_age_seconds",
		"Seconds since the start of the oldest flow data still waiting to be ingested. 0 when nothing is waiting.", []string{"tailnet"}, nil)
	pendingObjectsDesc = prometheus.NewDesc(namespace+"_poller_pending_objects",
		"Listed flow log objects waiting to be ingested.", []string{"tailnet"}, nil)
	diskFreeDesc = prometheus.NewDesc(namespace+"_db_disk_free_bytes",
		"Free space on the filesystem holding the database.", nil, nil)
	diskSizeDesc = prometheus.NewDesc(namespace+"_db_disk_size_bytes",
		"Size of the filesystem holding the database.", nil, nil)

	ingestDescs = []*prometheus.Desc{backlogAgeDesc, pendingObjectsDesc, diskFreeDesc, diskSizeDesc}

	auditUpDesc = prometheus.NewDesc(namespace+"_audit_up",
		"1 when audit ingest started, 0 when it is enabled but failed to start.", nil, nil)
	auditDBSizeDesc = prometheus.NewDesc(namespace+"_audit_db_size_bytes",
		"Size of the audit database file plus its WAL and shared-memory files.", nil, nil)
	auditPollerUpDesc = prometheus.NewDesc(namespace+"_audit_poller_up",
		"1 while the tailnet's audit poll loop is running.", []string{"tailnet", "backend"}, nil)
	auditLastSuccessDesc = prometheus.NewDesc(namespace+"_audit_poller_last_success_timestamp_seconds",
		"Unix time of the tailnet's last successful audit poll. 0 before the first one.", []string{"tailnet"}, nil)
	auditErrorsDesc = prometheus.NewDesc(namespace+"_audit_poller_errors_total",
		"Audit polls that failed since start.", []string{"tailnet"}, nil)
	auditEventsDesc = prometheus.NewDesc(namespace+"_audit_poller_ingested_events_total",
		"Audit events ingested since start.", []string{"tailnet"}, nil)
)

func collectBacklog(ch chan<- prometheus.Metric, id string, g services.IngestProgress, now time.Time) {
	age := 0.0
	if g.Unfilled != nil {
		age = max(now.Sub(g.Unfilled.Start).Seconds(), 0)
	}
	ch <- prometheus.MustNewConstMetric(backlogAgeDesc, prometheus.GaugeValue, age, id)
	ch <- prometheus.MustNewConstMetric(pendingObjectsDesc, prometheus.GaugeValue, float64(g.PendingObjects), id)
}

func collectDiskSpace(ch chan<- prometheus.Metric, store Store) {
	free, total, ok := store.DiskSpace()
	if !ok {
		return
	}
	ch <- prometheus.MustNewConstMetric(diskFreeDesc, prometheus.GaugeValue, float64(free))
	ch <- prometheus.MustNewConstMetric(diskSizeDesc, prometheus.GaugeValue, float64(total))
}

// InstrumentAudit adds audit health. Call it only when audit is enabled. A
// nil manager means audit failed to start.
func (m *Metrics) InstrumentAudit(mgr *services.AuditManager, dbPath string) {
	m.reg.MustRegister(&auditCollector{mgr: mgr, dbPath: dbPath})
}

type auditCollector struct {
	mgr    *services.AuditManager
	dbPath string
}

func (c *auditCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{auditUpDesc, auditDBSizeDesc, auditPollerUpDesc,
		auditLastSuccessDesc, auditErrorsDesc, auditEventsDesc} {
		ch <- d
	}
}

func (c *auditCollector) Collect(ch chan<- prometheus.Metric) {
	if c.mgr == nil {
		ch <- prometheus.MustNewConstMetric(auditUpDesc, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(auditUpDesc, prometheus.GaugeValue, 1)
	var size int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, err := os.Stat(c.dbPath + suffix); err == nil {
			size += info.Size()
		}
	}
	ch <- prometheus.MustNewConstMetric(auditDBSizeDesc, prometheus.GaugeValue, float64(size))
	for _, s := range c.mgr.MetricsSnapshot() {
		up := 0.0
		if s.Running {
			up = 1
		}
		ch <- prometheus.MustNewConstMetric(auditPollerUpDesc, prometheus.GaugeValue, up, s.TailnetID, s.Backend)
		ch <- prometheus.MustNewConstMetric(auditLastSuccessDesc, prometheus.GaugeValue, unixSeconds(s.LastSuccess), s.TailnetID)
		ch <- prometheus.MustNewConstMetric(auditErrorsDesc, prometheus.CounterValue, float64(s.PollErrors), s.TailnetID)
		ch <- prometheus.MustNewConstMetric(auditEventsDesc, prometheus.CounterValue, float64(s.EventsIngested), s.TailnetID)
	}
}
