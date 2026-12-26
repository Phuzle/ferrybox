// Settings > Shortcuts: every keyboard shortcut (lib/shortcuts.ts), and the
// switch for those that are one plain key.

import { toast } from "sonner"

import { ShortcutList } from "@/components/shortcuts"
import { Switch } from "@/components/ui/switch"
import { useSingleKeys } from "@/lib/shortcuts"
import { Setting } from "@/pages/settings-general"

export function ShortcutsSettings() {
  const [on, setOn] = useSingleKeys()
  return (
    <>
      <div className="border-b">
        <Setting title="Single-key shortcuts" note="Shortcuts of one plain key, such as D and G. For this browser only.">
          <Switch
            checked={on}
            aria-label="Single-key shortcuts"
            onCheckedChange={(on) => {
              setOn(on)
              toast.success(on ? "Single-key shortcuts are on" : "Single-key shortcuts are off")
            }}
          />
        </Setting>
      </div>
      <ShortcutList className="columns-[22rem] gap-x-16" />
    </>
  )
}
