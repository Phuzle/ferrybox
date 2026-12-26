import { RefreshCwIcon } from "lucide-react"

import { useNow } from "@/components/aws-bits"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { dateTime, timeAgo } from "@/lib/format"

// CheckAgain is for what ferrybox does not learn of by itself: AWS and the
// clusters have to be asked. It says when that was last done, and does it again.
// Everything else on the dashboard follows the daemon, and has no such button.
// The R key presses it (components/shortcuts.tsx).
export function CheckAgain({
  at,
  busy,
  disabled,
  size,
  onCheck,
}: {
  // at is when the oldest part of what shows was read (ISO, or ms); nothing
  // before the first answer.
  at?: string | number
  busy: boolean
  disabled?: boolean
  size?: "sm"
  onCheck: () => void
}) {
  const now = useNow()
  const iso = at ? new Date(at).toISOString() : undefined
  return (
    <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
      {iso && (
        <span className="text-xs whitespace-nowrap text-muted-foreground" title={dateTime(iso)}>
          Checked {timeAgo(iso, now)}
        </span>
      )}
      <Button data-check-again variant="outline" size={size} disabled={busy || disabled} onClick={onCheck}>
        {busy ? <Spinner data-icon="inline-start" /> : <RefreshCwIcon data-icon="inline-start" />}
        Check again
      </Button>
    </span>
  )
}
