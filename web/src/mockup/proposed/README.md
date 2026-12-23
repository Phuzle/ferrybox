# Proposed features in the mockup

A feature that ferrybox does not have, shown as if it did. Work only in this folder.

## Add one

1. Write its page: `web/src/mockup/proposed/<id>.tsx`, exporting a component without props.
2. Add it to `index.ts`:

   ```ts
   import { MapIcon } from "lucide-react"
   import { Restore } from "./restore"

   export const proposed: ProposedFeature[] = [
     { id: "restore", title: "Restore in two clicks", icon: MapIcon, area: "backups",
       summary: "Getting one file back takes five screens today.", component: Restore },
   ]
   ```

That is all. It gets an address in both directions (`/a/proposed/restore`, `/b/proposed/restore`), a place in both
navigations under "Proposed", a link on the screen of its `area`, an entry in the search box, and the "Proposed" mark.
The heading and summary are drawn for you, so start your page with its first section.

## What to build it from

```ts
import { useParts } from "@/mockup/parts"      // the current direction's own Section, Row, Facts
import { State, Ago, Lane, DayBars } from "@/mockup/bits"   // shared by both directions
import { useWorld } from "@/mockup/world"      // the example data: hosts, tunnels, backups, sign-ins
import { Go, to } from "@/mockup/route"        // links that stay in the current direction
import { Button } from "@/components/ui/button" // shadcn/ui, as everywhere
```

`const { Section, Row, Facts, id } = useParts()` gives the parts of the direction being looked at, so one component looks
right in both. If a feature should work differently in one, branch on `id` (`"a"` is Timetable, `"b"` is Places).

Example data of your own goes in this folder as a constant. Times must be relative to `useWorld().now`. No real names,
companies, hosts or accounts. Colours: `text-ok`, `text-warn`, `text-bad` and `bg-ok`, `bg-warn`, `bg-bad` mean a state and
nothing else; `text-muted-foreground` for the quiet parts; the primary button once per screen at most.
