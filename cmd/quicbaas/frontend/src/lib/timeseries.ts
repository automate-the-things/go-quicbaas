/**
 * Pure helpers for the Time-Series view: datetime-local <-> RFC 3339
 * conversion, the key=value tag filter parser and CSV export.
 */
import type { TSPoint } from '@quicbaas/sdk';

/**
 * localInputToRFC3339 converts a `datetime-local` input value (local time, no
 * zone, seconds optional) to an RFC 3339 UTC timestamp. Throws a readable
 * error for an empty or invalid value.
 */
export function localInputToRFC3339(v: string): string {
  if (!v || !v.trim()) {
    throw new Error('Date and time is required.');
  }
  const d = new Date(v);
  if (Number.isNaN(d.getTime())) {
    throw new Error(`Invalid date and time: "${v}".`);
  }
  return d.toISOString();
}

function pad(n: number): string {
  return String(n).padStart(2, '0');
}

/** toLocalInput formats a Date as a `datetime-local` value (local time, to the minute). */
export function toLocalInput(d: Date): string {
  return (
    `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}` +
    `T${pad(d.getHours())}:${pad(d.getMinutes())}`
  );
}

/** csvField quotes a field per RFC 4180 when it holds `,`, `"`, CR or LF. */
function csvField(s: string): string {
  return /[",\r\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

/**
 * pointsToCSV renders points as CSV: header `timestamp,metric,value,tags`,
 * one row per point, tags as `k=v;k2=v2`. Lines are joined with `\n`, with
 * no trailing newline.
 */
export function pointsToCSV(points: TSPoint[]): string {
  const lines = ['timestamp,metric,value,tags'];
  for (const p of points) {
    const tags = Object.entries(p.tags ?? {})
      .map(([k, v]) => `${k}=${v}`)
      .join(';');
    lines.push([p.timestamp, p.metric, String(p.value), tags].map(csvField).join(','));
  }
  return lines.join('\n');
}

/**
 * parseTagFilter parses `key=value,key2=value2` into a tag map. Blank input
 * yields an empty map; a pair without `=` or with an empty key throws.
 */
export function parseTagFilter(s: string): Record<string, string> {
  const tags: Record<string, string> = {};
  for (const raw of s.split(',')) {
    const part = raw.trim();
    if (!part) continue;
    const eq = part.indexOf('=');
    if (eq <= 0) {
      throw new Error(`Tag filter "${part}" must be key=value.`);
    }
    tags[part.slice(0, eq).trim()] = part.slice(eq + 1).trim();
  }
  return tags;
}
