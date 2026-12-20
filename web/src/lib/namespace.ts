// The daemon's namespace (GET /v1/status): "ferrybox" for the installed
// ferrybox, "ferrybox-dev" for a development build. The dashboard marks any
// namespace but the installed one, so the two are never mixed up.

/** The installed ferrybox's namespace. */
export const releaseNamespace = "ferrybox"

/** What follows "ferrybox-" ("dev" for ferrybox-dev), or "" for the installed ferrybox. */
export function namespaceSuffix(namespace: string | undefined): string {
  if (!namespace || namespace === releaseNamespace) return ""
  const prefix = releaseNamespace + "-"
  return namespace.startsWith(prefix) ? namespace.slice(prefix.length) : namespace
}

/** The app's name as the browser title shows it: "ferrybox", or "ferrybox (dev)". */
export function appTitle(namespace: string | undefined): string {
  const suffix = namespaceSuffix(namespace)
  return suffix ? `${releaseNamespace} (${suffix})` : releaseNamespace
}

/**
 * The namespace's folder in ~/.ssh as the dashboard names it: GET
 * /v1/status ssh_dir ("~/.ssh/ferrybox-dev" for a development build), else
 * (an older daemon) ~/.ssh/<namespace>, as internal/ns derives it.
 */
export function sshFolder(status: { namespace?: string; ssh_dir?: string } | undefined): string {
  if (status?.ssh_dir) return status.ssh_dir
  return `~/.ssh/${status?.namespace || releaseNamespace}`
}
