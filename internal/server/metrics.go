package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/ws"
)

// healthzHandler serves GET /healthz: an unauthenticated liveness/readiness
// probe that runs a fast SELECT 1 against SQLite (Phase 4.2).
func healthzHandler(database *db.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if database == nil || database.Ping(ctx) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"error"}` + "\n"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
	}
}

// metricsCollector gathers hytte operational counters and gauges for the
// opt-in Prometheus /metrics listener (Phase 4.2, zero external dependencies).
type metricsCollector struct {
	startedAt time.Time
	version   string
	db        *db.DB
	dbPath    string
	hub       *ws.Hub

	httpRequests  atomic.Uint64
	pushSentOK    atomic.Uint64
	pushSentGone  atomic.Uint64
	pushSentError atomic.Uint64
}

func newMetricsCollector(version string, database *db.DB, dbPath string, hub *ws.Hub) *metricsCollector {
	if version == "" {
		version = "dev"
	}
	return &metricsCollector{
		startedAt: time.Now(),
		version:   version,
		db:        database,
		dbPath:    dbPath,
		hub:       hub,
	}
}

// wrapHTTP increments hytte_http_requests_total for every HTTP request handled
// by the public server.
func (m *metricsCollector) wrapHTTP(next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.httpRequests.Add(1)
		next.ServeHTTP(w, r)
	})
}

func (m *metricsCollector) recordPush(status string) {
	if m == nil {
		return
	}
	switch status {
	case "ok":
		m.pushSentOK.Add(1)
	case "gone":
		m.pushSentGone.Add(1)
	default:
		m.pushSentError.Add(1)
	}
}

func (m *metricsCollector) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", m.serveMetrics)
	mux.HandleFunc("GET /healthz", healthzHandler(m.db))
	return mux
}

func (m *metricsCollector) serveMetrics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	var wsConns, activeUsers, huddleRooms, huddlePeers int
	if m.hub != nil {
		wsConns, activeUsers = m.hub.Stats()
		huddleRooms, huddlePeers = m.hub.HuddleStats()
	}

	up := 0
	var msgTotal, uploadBytes int64
	if m.db != nil && m.db.Ping(ctx) == nil {
		up = 1
		msgTotal, uploadBytes, _ = m.db.MetricsCounts(ctx)
	}

	var dbBytes int64
	if m.dbPath != "" {
		for _, p := range []string{m.dbPath, m.dbPath + "-wal"} {
			if st, err := os.Stat(p); err == nil {
				dbBytes += st.Size()
			}
		}
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	uptime := time.Since(m.startedAt).Seconds()
	if uptime < 0 {
		uptime = 0
	}

	var buf bytes.Buffer
	writeMetric(&buf, "hytte_build_info", "gauge", "Build version metadata for hytte.",
		fmt.Sprintf("hytte_build_info{version=%s} 1", promQuote(m.version)))
	writeMetric(&buf, "hytte_up", "gauge", "Whether the hytte SQLite database is reachable (1 = healthy, 0 = error).",
		fmt.Sprintf("hytte_up %d", up))
	writeMetric(&buf, "hytte_ws_connections", "gauge", "Current number of open WebSocket client connections.",
		fmt.Sprintf("hytte_ws_connections %d", wsConns))
	writeMetric(&buf, "hytte_active_users", "gauge", "Current number of distinct connected users.",
		fmt.Sprintf("hytte_active_users %d", activeUsers))
	writeMetric(&buf, "hytte_huddles_active", "gauge", "Current number of active audio/video huddle rooms.",
		fmt.Sprintf("hytte_huddles_active %d", huddleRooms))
	writeMetric(&buf, "hytte_huddle_participants", "gauge", "Current total participants across active huddles.",
		fmt.Sprintf("hytte_huddle_participants %d", huddlePeers))
	writeMetric(&buf, "hytte_messages_total", "gauge", "Total encrypted messages currently stored in SQLite.",
		fmt.Sprintf("hytte_messages_total %d", msgTotal))
	writeMetric(&buf, "hytte_uploads_bytes", "gauge", "Total tracked encrypted upload bytes stored on disk.",
		fmt.Sprintf("hytte_uploads_bytes %d", uploadBytes))
	writeMetric(&buf, "hytte_db_bytes", "gauge", "Total size in bytes of the SQLite database and WAL file.",
		fmt.Sprintf("hytte_db_bytes %d", dbBytes))
	writeMetric(&buf, "hytte_push_sent_total", "counter", "Total Web Push wake-up notifications sent by delivery status.",
		fmt.Sprintf("hytte_push_sent_total{status=\"ok\"} %d", m.pushSentOK.Load()),
		fmt.Sprintf("hytte_push_sent_total{status=\"gone\"} %d", m.pushSentGone.Load()),
		fmt.Sprintf("hytte_push_sent_total{status=\"error\"} %d", m.pushSentError.Load()),
	)
	writeMetric(&buf, "hytte_http_requests_total", "counter", "Total HTTP requests handled by the hytte server.",
		fmt.Sprintf("hytte_http_requests_total %d", m.httpRequests.Load()))
	writeMetric(&buf, "process_uptime_seconds", "gauge", "Seconds since the hytte process started.",
		fmt.Sprintf("process_uptime_seconds %.3f", uptime))
	writeMetric(&buf, "go_goroutines", "gauge", "Number of Go goroutines that currently exist.",
		fmt.Sprintf("go_goroutines %d", runtime.NumGoroutine()))
	writeMetric(&buf, "go_memstats_alloc_bytes", "gauge", "Number of bytes allocated on the Go heap and currently in use.",
		fmt.Sprintf("go_memstats_alloc_bytes %d", mem.Alloc))
	writeMetric(&buf, "go_memstats_heap_inuse_bytes", "gauge", "Number of heap bytes in in-use spans.",
		fmt.Sprintf("go_memstats_heap_inuse_bytes %d", mem.HeapInuse))
	writeMetric(&buf, "go_memstats_sys_bytes", "gauge", "Number of bytes of memory obtained from the OS by the Go runtime.",
		fmt.Sprintf("go_memstats_sys_bytes %d", mem.Sys))
	writeMetric(&buf, "go_gc_cycles_total", "counter", "Completed Go garbage collection cycles.",
		fmt.Sprintf("go_gc_cycles_total %d", mem.NumGC))

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func writeMetric(buf *bytes.Buffer, name, kind, help string, samples ...string) {
	fmt.Fprintf(buf, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
	for _, s := range samples {
		buf.WriteString(s)
		buf.WriteByte('\n')
	}
}

var promReplacer = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func promQuote(s string) string {
	return `"` + promReplacer.Replace(s) + `"`
}
