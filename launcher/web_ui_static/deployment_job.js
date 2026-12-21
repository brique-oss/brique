// Whether a deployment job the Launcher reports is the one this form checked and started: same SSH host and
// directory. The deployment starts with the destination the check resolved (d.result), so an empty Deployment
// directory, which means ~/brique/<name>, is compared through that resolution and not as typed.
export function followsDeployment(job, draft) {
  const target = job?.target;
  if (!target || !draft) return false;
  const host = draft.result?.host || (draft.host || "").trim();
  const directory = draft.result?.directory || (draft.directory || "").trim();
  return target.host === host && target.directory === directory;
}

// How long the running job has been on its current step, for the page: "", "12 s" or "3 min 05 s". A job that ended,
// or without a start time, shows none.
export function stepElapsed(job, now = Date.now()) {
  const since = Date.parse(job?.step_since || "");
  if (!job?.running || Number.isNaN(since)) return "";
  const seconds = Math.max(0, Math.floor((now - since) / 1000));
  if (seconds < 60) return `${seconds} s`;
  return `${Math.floor(seconds / 60)} min ${String(seconds % 60).padStart(2, "0")} s`;
}
