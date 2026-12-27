import { alertsApi, alertsKeys, type Alerting } from "@/lib/alerts"
import { queryCache } from "@/lib/query"

// saveAlerting keeps the quiet hours and what else holds for all alerts.
export const saveAlerting = (s: Alerting) => async () => queryCache.set<Alerting>(alertsKeys.settings, (await alertsApi.save(s)) ?? s)
