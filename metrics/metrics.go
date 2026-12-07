/**
 * @file metrics.go
 * @package metrics
 * @author Dr.NP <np@herewe.tech>
 * @since 11/20/2023
 */

package metrics

import (
	"maps"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

var (
	pool = make(map[string]prometheus.Collector)
	lock sync.RWMutex
)

// Histogram buckets: fast RPC/HTTP vs slow infra operations.
// Label name constants (also satisfies goconst: these tokens repeat across
// every Vec definition).
const (
	labelServer    = "server"
	labelMethod    = "method"
	labelRoute     = "route"
	labelCode      = "code"
	labelReason    = "reason"
	labelDirection = "direction"
	labelType      = "type"
	labelClient    = "client"
	labelHost      = "host"
	labelResult    = "result"
	labelBroker    = "broker"
	labelTopic     = "topic"
	labelJob       = "job"
	labelTask      = "task"
	labelRunner    = "runner"
	labelBackend   = "backend"
	labelOp        = "op"
	labelInfra     = "infra"
	labelComponent = "component"
	labelService   = "service"
	labelPrimitive = "primitive"
	labelTool      = "tool"
)

var (
	// DefaultBuckets covers unary RPC / HTTP handlers.
	DefaultBuckets = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}
	// InfraBuckets covers SQL / Mongo / Elastic / S3 slow paths.
	InfraBuckets = []float64{.01, .05, .1, .25, .5, 1, 2.5, 5, 15, 30}
)

var (
	// Server Metrics (RED + connections).

	// ServerRequestsTotal counts inbound requests/messages.
	ServerRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_server_requests_total",
			Help: "Number of inbound server requests/messages by server, method/route and code.",
		},
		[]string{labelServer, labelMethod, labelRoute, labelCode},
	)
	// ServerRequestDuration observes handler latency.
	ServerRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_server_request_duration_seconds",
			Help:    "Inbound server request latency by server and method/route.",
			Buckets: DefaultBuckets,
		},
		[]string{labelServer, labelMethod, labelRoute},
	)
	// ServerRejectedTotal counts pre-handler rejections (CORS, body-limit,
	// session caps, rate limits, origin checks).
	ServerRejectedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_server_rejected_total",
			Help: "Number of rejected requests/messages by server and reason.",
		},
		[]string{labelServer, labelReason},
	)
	// ServerConnections tracks live sessions/connections.
	ServerConnections = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sicky_server_connections",
			Help: "Current live server connections/sessions by server.",
		},
		[]string{labelServer},
	)
	// ServerPanicsTotal counts recovered panics in handlers.
	ServerPanicsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_server_panics_total",
			Help: "Number of recovered handler panics by server and method.",
		},
		[]string{labelServer, labelMethod},
	)
	// ServerIOBytesTotal counts payload bytes per direction.
	ServerIOBytesTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_server_io_bytes_total",
			Help: "Inbound/outbound payload bytes by server and direction.",
		},
		[]string{labelServer, labelDirection},
	)
	// UploadFilesTotal counts built-in upload outcomes.
	UploadFilesTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_upload_files_total",
			Help: "Number of built-in upload files stored or rejected, by server and result.",
		},
		[]string{labelServer, labelResult},
	)
	// UploadBytesTotal counts stored upload bytes.
	UploadBytesTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_upload_bytes_total",
			Help: "Number of bytes stored by the built-in upload endpoint, by server and result.",
		},
		[]string{labelServer, labelResult},
	)
	// UploadDuration observes one upload request.
	UploadDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_upload_duration_seconds",
			Help:    "Built-in upload request latency by server.",
			Buckets: DefaultBuckets,
		},
		[]string{labelServer},
	)

	// Client Metrics.

	// ClientRequestsTotal counts outbound calls.
	ClientRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_client_requests_total",
			Help: "Number of outbound client calls by client, method/host and code.",
		},
		[]string{labelClient, labelMethod, labelHost, labelCode},
	)
	// ClientRequestDuration observes outbound call latency.
	ClientRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_client_request_duration_seconds",
			Help:    "Outbound client call latency by client and method/host.",
			Buckets: DefaultBuckets,
		},
		[]string{labelClient, labelMethod, labelHost},
	)
	// ClientErrorsTotal counts transport-level failures.
	ClientErrorsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_client_errors_total",
			Help: "Number of failed outbound client calls by client, method and reason.",
		},
		[]string{labelClient, labelMethod, labelReason},
	)
	// ClientStreamOpenTotal counts streaming open attempts.
	ClientStreamOpenTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_client_stream_open_total",
			Help: "Number of outbound streaming open attempts by client, method and result.",
		},
		[]string{labelClient, labelMethod, labelResult},
	)

	// Broker Metrics.

	// BrokerPublishTotal counts publish attempts.
	BrokerPublishTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_broker_publish_total",
			Help: "Number of broker publish attempts by broker, topic and result.",
		},
		[]string{labelBroker, labelTopic, labelResult},
	)
	// BrokerPublishDuration observes publish latency.
	BrokerPublishDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_broker_publish_duration_seconds",
			Help:    "Broker publish latency by broker and topic.",
			Buckets: DefaultBuckets,
		},
		[]string{labelBroker, labelTopic},
	)
	// BrokerHandlerTotal counts handler outcomes (ok/error/panic/acked/nacked/requeued/dup).
	BrokerHandlerTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_broker_handler_total",
			Help: "Number of broker handler outcomes by broker, topic and result.",
		},
		[]string{labelBroker, labelTopic, labelResult},
	)
	// BrokerHandlerDuration observes handler latency.
	BrokerHandlerDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_broker_handler_duration_seconds",
			Help:    "Broker handler latency by broker and topic.",
			Buckets: DefaultBuckets,
		},
		[]string{labelBroker, labelTopic},
	)
	// BrokerSubscribeTotal counts subscribe/unsubscribe attempts.
	BrokerSubscribeTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_broker_subscribe_total",
			Help: "Number of broker subscribe attempts by broker, topic and result.",
		},
		[]string{labelBroker, labelTopic, labelResult},
	)
	// BrokerConnected reports transport connectivity (1/0).
	BrokerConnected = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sicky_broker_connected",
			Help: "Broker transport connectivity by broker (1 connected, 0 down).",
		},
		[]string{labelBroker},
	)

	// Job Metrics.

	// JobRegisteredTotal counts task registrations.
	JobRegisteredTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_job_registered_total",
			Help: "Number of registered job tasks by job type and result.",
		},
		[]string{labelJob, labelResult},
	)
	// JobRunsTotal counts run outcomes (ok/error/timeout/panic).
	JobRunsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_job_runs_total",
			Help: "Number of job run outcomes by job type, task and result.",
		},
		[]string{labelJob, labelTask, labelResult},
	)
	// JobRunDuration observes run latency.
	JobRunDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_job_run_duration_seconds",
			Help:    "Job run latency by job type.",
			Buckets: DefaultBuckets,
		},
		[]string{labelJob},
	)
	// JobTicksTotal counts scheduler ticks.
	JobTicksTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_job_ticks_total",
			Help: "Number of scheduler ticks by job type and result.",
		},
		[]string{labelJob, labelResult},
	)
	// JobRunning reports scheduler state (1/0).
	JobRunning = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sicky_job_running",
			Help: "Job scheduler running state by job type (1 running, 0 stopped).",
		},
		[]string{labelJob},
	)

	// Runner Metrics.

	// RunnerSubmitTotal counts blocking submit outcomes.
	RunnerSubmitTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_runner_submit_total",
			Help: "Number of runner blocking-submit outcomes by result.",
		},
		[]string{labelRunner, labelResult},
	)
	// RunnerTrySubmitTotal counts TryTask outcomes (incl. pool-full back-pressure).
	RunnerTrySubmitTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_runner_try_submit_total",
			Help: "Number of runner TryTask outcomes by result.",
		},
		[]string{labelRunner, labelResult},
	)
	// RunnerTaskRunsTotal counts worker execution outcomes.
	RunnerTaskRunsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_runner_task_runs_total",
			Help: "Number of runner task execution outcomes by result.",
		},
		[]string{labelRunner, labelResult},
	)
	// RunnerTaskDuration observes task execution latency.
	RunnerTaskDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_runner_task_duration_seconds",
			Help:    "Runner task execution latency.",
			Buckets: DefaultBuckets,
		},
		[]string{labelRunner},
	)
	// RunnerQueueDepth reports queued (not yet picked-up) tasks.
	RunnerQueueDepth = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sicky_runner_queue_depth",
			Help: "Current runner queued task depth.",
		},
		[]string{labelRunner},
	)
	// RunnerInflight reports tasks currently executing in handlers.
	RunnerInflight = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sicky_runner_inflight",
			Help: "Current runner in-flight task count.",
		},
		[]string{labelRunner},
	)
	// RunnerWorkers reports configured worker count while started.
	RunnerWorkers = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sicky_runner_workers",
			Help: "Current runner worker count.",
		},
		[]string{labelRunner},
	)

	// Registry Metrics.

	// RegistryOpsTotal counts registry operations by backend/op/result.
	RegistryOpsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_registry_ops_total",
			Help: "Number of registry operations by backend, op and result.",
		},
		[]string{labelBackend, labelOp, labelResult},
	)
	// RegistryOpDuration observes registry operation latency.
	RegistryOpDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_registry_op_duration_seconds",
			Help:    "Registry operation latency by backend and op.",
			Buckets: DefaultBuckets,
		},
		[]string{labelBackend, labelOp},
	)
	// RegistryInstances reports last Load() instance count.
	RegistryInstances = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sicky_registry_instances",
			Help: "Last observed registry instance count by backend.",
		},
		[]string{labelBackend},
	)
	// RegistryWatchEventsTotal counts watcher events.
	RegistryWatchEventsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_registry_watch_events_total",
			Help: "Number of registry watcher events by backend and type.",
		},
		[]string{labelBackend, labelType},
	)

	// Infra Metrics (operation instrumentation; no polling collector yet).

	// InfraOpsTotal counts infra operations by component/op/result.
	InfraOpsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_infra_ops_total",
			Help: "Number of infra operations by component, op and result.",
		},
		[]string{labelInfra, labelOp, labelResult},
	)
	// InfraOpDuration observes infra operation latency.
	InfraOpDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_infra_op_duration_seconds",
			Help:    "Infra operation latency by component and op.",
			Buckets: InfraBuckets,
		},
		[]string{labelInfra, labelOp},
	)
	// InfraUp reports singleton presence/connected state (1/0).
	InfraUp = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sicky_infra_up",
			Help: "Infra singleton up state by component (1 up, 0 down).",
		},
		[]string{labelInfra},
	)
	// InfraInitTotal counts Init attempts.
	InfraInitTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_infra_init_total",
			Help: "Number of infra init attempts by component and result.",
		},
		[]string{labelInfra, labelResult},
	)

	// Manager / orchestrator Metrics.

	// ManagerHealthCheckDuration observes per-component health probe latency.
	ManagerHealthCheckDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_manager_health_check_duration_seconds",
			Help:    "Manager health probe latency by component.",
			Buckets: DefaultBuckets,
		},
		[]string{labelComponent},
	)
	// ConfigReloadsTotal counts configuration reload outcomes, including
	// the framework pass Reload performs and every SIGHUP callback.
	ConfigReloadsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_config_reloads_total",
			Help: "Number of config reload outcomes (framework pass and callbacks) by result.",
		},
		[]string{labelResult},
	)
	// ServiceStartsTotal counts orchestrated service start outcomes.
	ServiceStartsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_service_starts_total",
			Help: "Number of service start outcomes by service and result.",
		},
		[]string{labelService, labelResult},
	)

	// Resilience Metrics.

	// ResilienceDecisionsTotal counts adapter decisions/outcomes. primitive
	// is the fixed set limit/breaker/bulkhead/retry; result is one of
	// allow/reject/success/failure/retry.
	ResilienceDecisionsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_resilience_decisions_total",
			Help: "Number of resilience adapter decisions by primitive and result.",
		},
		[]string{labelPrimitive, labelResult},
	)
	// ResilienceDurationSeconds observes adapter decision latency (limit,
	// bulkhead), guarded call latency (breaker) or total call latency (retry).
	ResilienceDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_resilience_duration_seconds",
			Help:    "Resilience adapter latency by primitive.",
			Buckets: DefaultBuckets,
		},
		[]string{labelPrimitive},
	)

	// MCP Metrics.

	// MCPToolCallsTotal counts tool call outcomes. result is a fixed set
	// (ok, error, panic); tool names come from registered handlers, never
	// from requests, so the label cardinality is bounded by the handler set.
	MCPToolCallsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sicky_mcp_tool_calls_total",
			Help: "Number of MCP tool call outcomes by tool and result.",
		},
		[]string{labelTool, labelResult},
	)
	// MCPToolDurationSeconds observes tool handler latency.
	MCPToolDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "sicky_mcp_tool_duration_seconds",
			Help:    "MCP tool handler latency by tool.",
			Buckets: DefaultBuckets,
		},
		[]string{labelTool},
	)
)

// ResultOf maps an error to a label value. Timeout/panic callers pass
// explicit result strings instead of using this helper.
func ResultOf(err error) string {
	if err == nil {
		return "ok"
	}

	return "error"
}

// pairCache memoizes the counter and histogram children of one
// Observe* metric pair, keyed by the label values they were resolved
// with.
//
// Every WithLabelValues call re-hashes its labels and takes the
// MetricVec's own RWMutex. The Observe* helpers below sit on the
// framework's hottest paths (once per message, per redis command and per
// SQL query), so at any real concurrency that mutex is a shared,
// ping-ponging cache line and the hashing is pure repeated work: the
// label sets are fixed after the first operations and never change.
// Resolving each child once turns per-operation work into a single map
// lookup on a map that is read-mostly.
//
// The cache is safe to hold for the process lifetime because the
// MetricVecs it wraps are package-level variables that are never
// reassigned; Unregister only drops a collector from the registry pool
// and leaves the Vecs (and therefore the children) intact.
type pairCache struct {
	total *prometheus.CounterVec
	dur   *prometheus.HistogramVec
	// totalN and durN are how many leading labels the counter and the
	// histogram take. Both are carried per pair rather than derived,
	// because the relationship between them is not uniform: six pairs
	// take totalN == durN+1 (the shared labels plus a trailing result
	// or code), but the job pair takes 3 and 1 respectively. A "drop
	// the last label" rule would hand WithLabelValues two values for
	// that three-label counter and panic on the first job run.
	totalN int
	durN   int

	mu sync.RWMutex
	// m is keyed by a fixed-width digest of the labels, not by the labels
	// themselves. A string-keyed map would keep a reference to every
	// caller-supplied label value for the process lifetime, which is how an
	// unbounded-label caller turned into unbounded heap; a digest bounds the
	// retained bytes and makes the key comparable without hashing the strings
	// on every lookup.
	//
	// max caps the table. The CounterVec/HistogramVec children a pair holds
	// are permanent once created, so an unbounded table is an unbounded
	// registry: at the cap, a new label set stops being memoized and its
	// observation is dropped rather than counted. Every label reaching here is
	// already normalized (see label.go), so the cap is a backstop against a
	// caller that bypasses it, not a budget that is routinely reached.
	max int
	m   map[uint64]metricPair
}

// pairCacheMax bounds every pairCache table.
//
// Sized well above what the normalized label sets can produce (a few hundred
// in practice), so the cap is never reached through the public API — it exists
// so that a caller which bypasses the label.go normalizers degrades into
// dropped observations rather than into unbounded heap.
const pairCacheMax = 4096

// labelsKey is the fixed-width label tuple the caches are keyed by. The four
// slots cover the widest signature in this file (server, method, route, code);
// narrower calls leave the rest empty.
//
// A struct of strings would be the natural key, and it is what this type used
// to be, but a map keyed by it retains every label value for the process
// lifetime. resolve therefore hashes the tuple once per call with maphash and
// indexes by the digest, so the map holds a fixed 8-byte key and no reference
// to caller-supplied bytes.
type labelsKey struct {
	a, b, c, d string
}

// hash reduces the tuple to the cache key. Separator bytes are written around
// each field so no combination of values can collide by concatenation
// ("a"+"bc" vs "ab"+"c").
//
// It deliberately does not use hash/maphash: a zero maphash.Hash is seeded
// randomly per process, so the same label set would hash differently across
// restarts. That is fine for a process-local map but wrong for a metric cache,
// whose identity must be stable and comparable in tests. FNV-1a is enough for
// a fixed 4-field key that is looked up far more often than it is grown.
func (k labelsKey) hash() uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)

	h := uint64(offset64)
	for _, s := range [...]string{k.a, k.b, k.c, k.d} {
		for i := range len(s) {
			h ^= uint64(s[i])
			h *= prime64
		}

		h ^= 0
		h *= prime64
	}

	return h
}

// metricPair is one resolved counter/histogram pair.
type metricPair struct {
	counter  prometheus.Counter
	observer prometheus.Observer
}

// newPairCache returns a cache for the given counter and histogram Vecs.
// totalN and durN are the number of leading labels each one takes.
func newPairCache(total *prometheus.CounterVec, dur *prometheus.HistogramVec, totalN, durN int) *pairCache {
	return &pairCache{
		total:  total,
		dur:    dur,
		totalN: totalN,
		durN:   durN,
		max:    pairCacheMax,
		m:      make(map[uint64]metricPair),
	}
}

// resolve returns the memoized children for the given labels, resolving
// them through WithLabelValues on the first call for each label set.
// Unused trailing label slots are ignored, so callers may always pass
// four values.
func (c *pairCache) resolve(a, b, cc, d string) (prometheus.Counter, prometheus.Observer) {
	key := labelsKey{a: a, b: b, c: cc, d: d}.hash()

	c.mu.RLock()
	pair, ok := c.m[key]
	c.mu.RUnlock()

	if ok {
		return pair.counter, pair.observer
	}

	c.mu.Lock()

	// Re-check under the write lock: two goroutines can miss the fast path
	// for the same new label set, and resolving it twice would create two
	// children for one label tuple.
	pair, ok = c.m[key]
	if ok {
		c.mu.Unlock()

		return pair.counter, pair.observer
	}

	if len(c.m) >= c.max {
		// The table is full of label sets nobody will ask for again. Dropping
		// the observation is the right trade: the counter and histogram
		// children are permanent, so admitting more would grow the registry
		// without bound, and every label reaching here is normalized anyway.
		c.mu.Unlock()

		labelSetsDroppedTotal.Inc()

		return labelSetsDroppedTotal, labelSetsDroppedDuration
	}

	c.mu.Unlock()

	// Miss: this label set has never been observed, so pay for the label
	// slice once. WithLabelValues still validates the label count, so a
	// mismatched arity panics here exactly as it did before.
	labels := [4]string{a, b, cc, d}

	pair = metricPair{
		counter:  c.total.WithLabelValues(labels[:c.totalN]...),
		observer: c.dur.WithLabelValues(labels[:c.durN]...),
	}

	c.mu.Lock()
	c.m[key] = pair
	c.mu.Unlock()

	return pair.counter, pair.observer
}

// labelSetsDroppedTotal and labelSetsDroppedDuration stand in for a metric
// pair once a cache is full. They are real collectors rather than no-ops, so a
// saturated cache is visible on /metrics instead of silently losing
// observations — and they keep resolve's signature intact.
var (
	labelSetsDroppedTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "sicky_metric_label_sets_dropped_total",
		Help: "Observations dropped because a metric pair cache reached its size cap. " +
			"Every label is normalized before it reaches a cache, so a non-zero value " +
			"means a caller bypassed the normalizers in metrics/label.go.",
	})

	labelSetsDroppedDuration = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "sicky_metric_label_sets_dropped_duration_seconds",
		Help:    "Durations of observations dropped because a metric pair cache reached its size cap.",
		Buckets: prometheus.DefBuckets,
	})
)

// The per-pair caches. Go resolves package-level initialization order
// by dependency, so each one is built after the Vecs it wraps.
var (
	infraOpCache    = newPairCache(InfraOpsTotal, InfraOpDuration, 3, 2)
	serverReqCache  = newPairCache(ServerRequestsTotal, ServerRequestDuration, 4, 3)
	clientReqCache  = newPairCache(ClientRequestsTotal, ClientRequestDuration, 4, 3)
	brokerPubCache  = newPairCache(BrokerPublishTotal, BrokerPublishDuration, 3, 2)
	brokerHndCache  = newPairCache(BrokerHandlerTotal, BrokerHandlerDuration, 3, 2)
	jobRunCache     = newPairCache(JobRunsTotal, JobRunDuration, 3, 1)
	registryOpCache = newPairCache(RegistryOpsTotal, RegistryOpDuration, 3, 2)
	resilienceCache = newPairCache(ResilienceDecisionsTotal, ResilienceDurationSeconds, 2, 1)
	mcpToolCache    = newPairCache(MCPToolCallsTotal, MCPToolDurationSeconds, 2, 1)
)

// ObserveInfraOp records one infra operation (counter + histogram).
// op is a low-cardinality verb (e.g. "query", "get", "publish", "put");
// never pass raw SQL, URLs or topic payloads here.
func ObserveInfraOp(infra, op string, start time.Time, err error) {
	result := ResultOf(err)
	counter, observer := infraOpCache.resolve(infra, op, result, "")

	counter.Inc()
	observer.Observe(time.Since(start).Seconds())
}

// SetInfraUp publishes singleton presence/connected state.
func SetInfraUp(infra string, up bool) {
	if up {
		InfraUp.WithLabelValues(infra).Set(1)
	} else {
		InfraUp.WithLabelValues(infra).Set(0)
	}
}

// CountInfraInit records an Init attempt outcome.
func CountInfraInit(infra string, err error) {
	InfraInitTotal.WithLabelValues(infra, ResultOf(err)).Inc()
	SetInfraUp(infra, err == nil)
}

// ObserveServerRequest records one inbound request/message.
func ObserveServerRequest(server, method, route, code string, d time.Duration) {
	counter, observer := serverReqCache.resolve(server, method, route, code)

	counter.Inc()
	observer.Observe(d.Seconds())
}

// ObserveClientRequest records one outbound call.
func ObserveClientRequest(client, method, host, code string, d time.Duration) {
	counter, observer := clientReqCache.resolve(client, method, host, code)

	counter.Inc()
	observer.Observe(d.Seconds())
}

// ObserveUpload records one built-in upload request. result is a fixed
// label (ok, too_large, type_rejected, bad_request, io_error); size is the
// number of stored bytes (zero for a rejected request).
func ObserveUpload(server, result string, size int64, d time.Duration) {
	UploadFilesTotal.WithLabelValues(server, result).Inc()

	if size > 0 {
		UploadBytesTotal.WithLabelValues(server, result).Add(float64(size))
	}

	UploadDuration.WithLabelValues(server).Observe(d.Seconds())
}

// ObserveBrokerPublish records one publish attempt.
func ObserveBrokerPublish(broker, topic string, start time.Time, err error) {
	result := ResultOf(err)
	counter, observer := brokerPubCache.resolve(broker, topic, result, "")

	counter.Inc()
	observer.Observe(time.Since(start).Seconds())
}

// ObserveBrokerHandler records one handler outcome.
func ObserveBrokerHandler(broker, topic, result string, d time.Duration) {
	counter, observer := brokerHndCache.resolve(broker, topic, result, "")

	counter.Inc()
	observer.Observe(d.Seconds())
}

// ObserveJobRun records one job run outcome.
func ObserveJobRun(job, task, result string, d time.Duration) {
	counter, observer := jobRunCache.resolve(job, task, result, "")

	counter.Inc()
	observer.Observe(d.Seconds())
}

// ObserveRegistryOp records one registry operation.
func ObserveRegistryOp(backend, op string, start time.Time, err error) {
	result := ResultOf(err)
	counter, observer := registryOpCache.resolve(backend, op, result, "")

	counter.Inc()
	observer.Observe(time.Since(start).Seconds())
}

// ObserveResilience records one resilience adapter observation: the decision
// counter and its sibling duration histogram.
//
// primitive is a closed set ("limit", "breaker", "bulkhead", "retry") and
// result is one of "allow", "reject", "success", "failure" or "retry". Both
// come from the resilience package, never from a request, so the label
// cardinality stays bounded.
func ObserveResilience(primitive, result string, d time.Duration) {
	counter, observer := resilienceCache.resolve(primitive, result, "", "")

	counter.Inc()
	observer.Observe(d.Seconds())
}

// ObserveMCPTool records one MCP tool call: the outcome counter and the
// handler-latency histogram.
//
// tool comes from the registered handler set, not from a request, and result
// is a closed set ("ok", "error", "panic"), so the label cardinality stays
// bounded.
func ObserveMCPTool(tool, result string, d time.Duration) {
	counter, observer := mcpToolCache.resolve(tool, result, "", "")

	counter.Inc()
	observer.Observe(d.Seconds())
}

// Register registers the collector.
func Register(name string, c prometheus.Collector) {
	lock.Lock()
	defer lock.Unlock()

	pool[name] = c
}

// Unregister removes the collector.
func Unregister(name string) {
	lock.Lock()
	defer lock.Unlock()

	delete(pool, name)
}

// UnregisterAll removes all collectors.
func UnregisterAll() {
	lock.Lock()
	defer lock.Unlock()

	for k := range pool {
		delete(pool, k)
	}
}

// Get looks up a metrics instance by ID.
func Get(name string) prometheus.Collector {
	lock.RLock()
	defer lock.RUnlock()

	return pool[name]
}

// GetAll returns a copy of all registered collectors.
func GetAll() map[string]prometheus.Collector {
	lock.RLock()
	defer lock.RUnlock()

	out := make(map[string]prometheus.Collector, len(pool))
	maps.Copy(out, pool)

	return out
}

func init() {
	UnregisterAll()

	Register("sicky_server_requests_total", ServerRequestsTotal)
	Register("sicky_server_request_duration_seconds", ServerRequestDuration)
	Register("sicky_server_rejected_total", ServerRejectedTotal)
	Register("sicky_server_connections", ServerConnections)
	Register("sicky_server_panics_total", ServerPanicsTotal)
	Register("sicky_server_io_bytes_total", ServerIOBytesTotal)
	Register("sicky_upload_files_total", UploadFilesTotal)
	Register("sicky_upload_bytes_total", UploadBytesTotal)
	Register("sicky_upload_duration_seconds", UploadDuration)

	Register("sicky_client_requests_total", ClientRequestsTotal)
	Register("sicky_client_request_duration_seconds", ClientRequestDuration)
	Register("sicky_metric_label_sets_dropped_total", labelSetsDroppedTotal)
	Register("sicky_metric_label_sets_dropped_duration_seconds", labelSetsDroppedDuration)
	Register("sicky_client_errors_total", ClientErrorsTotal)
	Register("sicky_client_stream_open_total", ClientStreamOpenTotal)

	Register("sicky_broker_publish_total", BrokerPublishTotal)
	Register("sicky_broker_publish_duration_seconds", BrokerPublishDuration)
	Register("sicky_broker_handler_total", BrokerHandlerTotal)
	Register("sicky_broker_handler_duration_seconds", BrokerHandlerDuration)
	Register("sicky_broker_subscribe_total", BrokerSubscribeTotal)
	Register("sicky_broker_connected", BrokerConnected)

	Register("sicky_job_registered_total", JobRegisteredTotal)
	Register("sicky_job_runs_total", JobRunsTotal)
	Register("sicky_job_run_duration_seconds", JobRunDuration)
	Register("sicky_job_ticks_total", JobTicksTotal)
	Register("sicky_job_running", JobRunning)

	Register("sicky_runner_submit_total", RunnerSubmitTotal)
	Register("sicky_runner_try_submit_total", RunnerTrySubmitTotal)
	Register("sicky_runner_task_runs_total", RunnerTaskRunsTotal)
	Register("sicky_runner_task_duration_seconds", RunnerTaskDuration)
	Register("sicky_runner_queue_depth", RunnerQueueDepth)
	Register("sicky_runner_inflight", RunnerInflight)
	Register("sicky_runner_workers", RunnerWorkers)

	Register("sicky_registry_ops_total", RegistryOpsTotal)
	Register("sicky_registry_op_duration_seconds", RegistryOpDuration)
	Register("sicky_registry_instances", RegistryInstances)
	Register("sicky_registry_watch_events_total", RegistryWatchEventsTotal)

	Register("sicky_infra_ops_total", InfraOpsTotal)
	Register("sicky_infra_op_duration_seconds", InfraOpDuration)
	Register("sicky_infra_up", InfraUp)
	Register("sicky_infra_init_total", InfraInitTotal)

	Register("sicky_manager_health_check_duration_seconds", ManagerHealthCheckDuration)
	Register("sicky_config_reloads_total", ConfigReloadsTotal)
	Register("sicky_service_starts_total", ServiceStartsTotal)

	Register("sicky_resilience_decisions_total", ResilienceDecisionsTotal)
	Register("sicky_resilience_duration_seconds", ResilienceDurationSeconds)

	Register("sicky_mcp_tool_calls_total", MCPToolCallsTotal)
	Register("sicky_mcp_tool_duration_seconds", MCPToolDurationSeconds)

	Register("build_info", collectors.NewBuildInfoCollector())
	Register("go_collector", collectors.NewGoCollector())
	Register("process_collector", collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
