/**
 * deleteSeries removes a time-series metric the E2E spec wrote.
 *
 * The daemon's DELETE /api/v1/timeseries/series (HandleDeleteSeries) reads
 * the metric from a JSON body `{"metric": ...}` and ignores the query
 * string, so the metric goes in the body. A 404 means the series is
 * already gone; any other non-ok answer is a refused delete and throws, so
 * a run that leaves its series behind fails instead of only warning.
 */
export async function deleteSeries(
  url: string,
  metric: string,
  fetchFn: (url: string, init?: RequestInit) => Promise<Response>,
): Promise<void> {
  const del = await fetchFn(url, {
    method: 'DELETE',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ metric }),
  });
  if (!del.ok && del.status !== 404) {
    throw new Error(`delete series ${metric} answered ${del.status}`);
  }
}

/**
 * cleanupSeriesIfWritten deletes the series only when a write may have
 * created it. When nothing was written (every test took the gated branch,
 * so the daemon may lack time-series and answer the DELETE 501) it returns
 * without a request; otherwise it awaits the strict deleteSeries.
 */
export async function cleanupSeriesIfWritten(
  mayHaveWritten: boolean,
  url: string,
  metric: string,
  fetchFn: (url: string, init?: RequestInit) => Promise<Response>,
): Promise<void> {
  if (!mayHaveWritten) return;
  await deleteSeries(url, metric, fetchFn);
}
