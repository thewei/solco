export type AgoStyle = "compact" | "long";

/** Format a Unix millisecond timestamp as a relative time string. */
export function formatAgo(ms: number, style: AgoStyle = "long", now: number = Date.now()): string {
  const secs = Math.max(0, Math.round((now - ms) / 1000));
  if (secs < 90) return "just now";
  const mins = Math.round(secs / 60);
  if (secs < 5400) return style === "compact" ? `${mins}m ago` : `${mins} min ago`;
  const hours = Math.round(secs / 3600);
  if (secs < 129600) return style === "compact" ? `${hours}h ago` : `${hours} h ago`;
  const days = Math.round(secs / 86400);
  return style === "compact" ? `${days}d ago` : `${days} d ago`;
}
