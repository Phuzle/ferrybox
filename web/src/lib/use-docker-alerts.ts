import { alertKeys, type AlertDetail, type AlertList, type AlertSettings } from "@/lib/docker-alerts"
import { usePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"

const pollMs = 10_000

const useKeys = () => alertKeys(usePlace().at)

export function useAlerts(ended?: number) {
  const keys = useKeys()
  return useQuery<AlertList>(ended === undefined ? keys.list : keys.more(ended), { pollMs })
}
export const useAlert = (id: string) => useQuery<AlertDetail>(useKeys().one(id), { pollMs })
export const useAlertSettings = () => useQuery<AlertSettings>(useKeys().settings)
