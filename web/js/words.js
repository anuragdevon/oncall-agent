// Plain-English names for the closed lists in the recording format.
export const CAUSES = {
  bad_deploy: ['Bad deploy', 'a release introduced the failure'], slow_query: ['Slow query', 'a database query became slow'],
  connection_leak: ['Connection leak', 'connections were taken and never given back'], retry_storm: ['Retry storm', 'retries piled load onto a struggling service'],
  config_error: ['Wrong setting', 'a configuration value was set wrongly'], external_dependency: ['Outside provider', 'a third party was slow or failing'],
  memory_leak: ['Memory leak', 'memory grew until the process died'], cache_failure: ['Cache failure', 'the cache stopped serving'],
  traffic_surge: ['Traffic surge', 'real demand rose beyond capacity'], expired_credential: ['Expired credential', 'a key, token or certificate ran out'],
  lock_contention: ['Lock contention', 'work queued behind one lock'], no_fault: ['No fault', 'a false alarm, the system was healthy'],
  disk_full: ['Disk full', 'a disk filled up'], dns_failure: ['DNS failure', 'names stopped resolving'], network_partition: ['Network split', 'services could not reach each other'],
  cpu_saturation: ['CPU exhausted', 'legitimate work used all the CPU'], queue_backlog: ['Queue backlog', 'a consumer fell behind its queue'], clock_skew: ['Clock skew', 'hosts disagreed about the time'],
};
export const causeName = (c) => CAUSES[c]?.[0] || c || 'No answer';
export const causeNote = (c) => CAUSES[c]?.[1] || '';
export function fixText(f) {
  if (!f) return 'No fix suggested';
  const on = f.service || 'the service';
  if (f.kind === 'rollback') return `Roll back ${on}${f.value ? ` to ${f.value}` : ''}`;
  if (f.kind === 'restart') return `Restart ${on}`;
  if (f.kind === 'set_config') return `Set ${f.key || 'a setting'} to ${f.value || '(empty)'} on ${on}`;
  return 'Change nothing';
}
export const splitName = (s) => (s === 'held_out' ? 'Held-out incidents' : s === 'dev' ? 'Practice incidents' : s);
