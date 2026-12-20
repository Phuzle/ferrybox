import type { Status } from "@/lib/api"
import { sshFolder } from "@/lib/namespace"
import { useQuery } from "@/lib/use-query"

// useSSHFolder is this daemon's folder in ~/.ssh ("~/.ssh/ferrybox", or
// "~/.ssh/ferrybox-dev" for a development build) for help text, from the
// status the shell already polls.
export function useSSHFolder(): string {
  const status = useQuery<Status>("/v1/status", { staleMs: 60_000 })
  return sshFolder(status.data)
}
