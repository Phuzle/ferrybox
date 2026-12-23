// Proposed features (T-94): the registry. One entry here is one page, in
// both directions. See README.md in this folder.

import { ClipboardCheckIcon, HardDriveIcon, HistoryIcon, ListTreeIcon, ShieldCheckIcon } from "lucide-react"

import { Restore } from "./restore"
import { SetUp } from "./set-up"
import { Storage } from "./storage"
import { TestRestores } from "./test-restores"
import { Timeline } from "./timeline"
import type { ProposedFeature } from "./types"

export const proposed: ProposedFeature[] = [
  { id: "test-restores", title: "Test restores", icon: ShieldCheckIcon, area: "backups", summary: "An empty database passes every check today. ferrybox opens your backups and tells you when one is no good.", component: TestRestores },
  { id: "set-up", title: "Set up a backup", icon: ClipboardCheckIcon, area: "backups", summary: "The form ends in a long command today. Fill it in here, then approve it with one short command on this Mac.", component: SetUp },
  { id: "restore", title: "Get data back", icon: HistoryIcon, area: "backups", summary: "Restoring starts from a list of snapshots today. Here you say when it still worked.", component: Restore },
  { id: "timeline", title: "Timeline", icon: ListTreeIcon, area: "home", summary: "Activity forgets after 10 minutes. This is everything that happened, in one list, for 90 days.", component: Timeline },
  { id: "storage", title: "Storage", icon: HardDriveIcon, area: "backups", summary: "Nothing says how big all backups are, or when this Mac's disk is full. You find out when one fails.", component: Storage },
]
