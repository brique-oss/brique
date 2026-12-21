// A command on a remote instance goes over SSH and can take a while: the page says, above every tab, that one is
// running and what it is, until the server answers. state is the per-remote state of the page (remote, security,
// models); the answer is the text to show, or "" when nothing runs.
export function remoteActivity({ remote = {}, security = {}, models = {} } = {}) {
  const step = (text) => (text && text !== "…" ? ` · ${text}` : "");
  if (remote.updating) return `Update in progress on the server${step(remote.feedback)}`;
  if (remote.jobRunning === "backup") return `Backup in progress on the server${step(remote.feedback)}`;
  if (remote.jobRunning === "publish") return `Web UI publication in progress on the server${step(remote.feedback)}`;
  if (remote.jobRunning) return `Operation in progress on the server${step(remote.feedback)}`;
  if (remote.gitBusy) return "Git operation in progress on the server…";
  if (remote.busy) return `Command in progress on the server${step(remote.feedback)}`;
  if (security.busy) return "BriqueSec command in progress on the server…";
  if (models.busy) return "Models command in progress on the server…";
  return "";
}
