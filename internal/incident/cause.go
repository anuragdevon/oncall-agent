package incident

type Cause string

// Causes is the closed list the agent must choose from. It is longer than the set of
// incidents we stage, so elimination alone can't reveal the answer.
var Causes = map[Cause]string{
	"bad_deploy":          "a code change in a release introduced the failure",
	"slow_query":          "a database query became slow",
	"connection_leak":     "connections are taken from a pool and not returned",
	"retry_storm":         "retries multiply load on a struggling dependency",
	"config_error":        "a configuration value was set wrongly",
	"external_dependency": "a third party outside our control is failing or slow",
	"memory_leak":         "memory grows until the process is restarted or killed",
	"cache_failure":       "a cache stopped serving, so load fell through to its source",
	"traffic_surge":       "genuine demand rose beyond capacity",
	"expired_credential":  "a key, token or certificate expired",
	"lock_contention":     "work is serialised behind a contended lock",
	"no_fault":            "false alarm: a brief or expected blip that cleared by itself and needs no action",
	"disk_full":           "a disk or volume filled up",
	"dns_failure":         "names stopped resolving",
	"network_partition":   "services can't reach each other",
	"cpu_saturation":      "CPU is exhausted by legitimate work",
	"queue_backlog":       "a consumer fell behind its queue",
	"clock_skew":          "clocks disagree between hosts",
}
