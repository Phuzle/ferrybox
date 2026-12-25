// "Good to know" on Home, without React: a few true and useful things that
// ferrybox can do, one at a time. A tip shows only when it fits what is here
// and what it is about is not used yet.

import type { IllustrationName } from "@/components/illustrations"
import type { StepSources } from "@/lib/get-started"
import { hostHref } from "@/lib/links"
import { testsPath } from "@/lib/restore-tests"

export type TipSources = StepSources & { rotations?: number }

export type Tip = {
  id: string
  text: string
  // picture shows where the tip has a card with room for it.
  picture: IllustrationName
  label: string
  href: string | ((s: TipSources) => string)
  // fits: there is something here to use it with.
  fits: (s: TipSources) => boolean
  // used: it is in use already. Left out when ferrybox cannot tell.
  used?: (s: TipSources) => boolean
}

const backedUp = (s: TipSources) => !!s.apps?.some((a) => a.snapshots > 0)
const outside = (s: TipSources) => (s.keys?.ssh_dir ?? []).filter((f) => f.HasPrivate && !f.imported)

export const tips: Tip[] = [
  {
    id: "import-key",
    text: "A key file in ~/.ssh can move into the Keychain. ssh and git go on using it.",
    picture: "keys",
    label: "Import a key",
    href: "/keys?new=import",
    fits: (s) => s.keys?.secret_store === "keychain" && outside(s).length > 0,
  },
  {
    id: "test-often",
    text: "ferrybox can test your backups by itself: after each one, every week or every month.",
    picture: "tests",
    label: "Choose how often",
    href: testsPath,
    fits: (s) => !!s.tests && backedUp(s),
    used: (s) => !!s.tests?.apps.some((a) => a.often !== "off"),
  },
  {
    id: "server-setup",
    text: "A new Ubuntu or Debian server gets a user, a firewall and safer SSH from its page. A change that would lock you out undoes itself.",
    picture: "hosts",
    label: "Open hosts",
    href: "/ssh/hosts",
    fits: (s) => !!s.hosts?.length,
  },
  {
    id: "alerts",
    text: "ferrybox alerts you on the desktop when a host goes down or a backup is late. You choose which alerts you get.",
    picture: "welcome",
    label: "Choose alerts",
    href: "/settings/notifications",
    fits: () => true,
  },
  {
    id: "database-tunnel",
    text: "A private AWS database can have a port on this computer, through Session Manager.",
    picture: "databases",
    label: "Open databases",
    href: "/aws/databases",
    fits: (s) => !!s.aws?.length,
    used: (s) => !!s.forwards?.some((f) => f.via === "ssm"),
  },
  {
    id: "rotate",
    text: "Rotate replaces a key on all its hosts. The old one goes only after the new one has logged in.",
    picture: "keys",
    label: "Open keys",
    href: "/keys",
    fits: (s) => !!s.keys?.keys.some((k) => k.hosts?.length),
    used: (s) => !!s.rotations,
  },
  {
    id: "send-files",
    text: "Drop files on a host's page to send them there, without scp.",
    picture: "hosts",
    label: "Send files",
    href: (s) => (s.hosts?.length === 1 ? hostHref(s.hosts[0].name) : "/ssh/hosts"),
    fits: (s) => !!s.hosts?.length,
  },
  {
    id: "one-file",
    text: "You do not have to restore everything: open a snapshot and take out one folder or file.",
    picture: "snapshots",
    label: "Open snapshots",
    href: "/sync/snapshots",
    fits: backedUp,
  },
  {
    id: "disk-full",
    text: "Storage says when this disk will be full if your backups go on growing like now.",
    picture: "storage",
    label: "Open storage",
    href: "/sync/storage",
    fits: backedUp,
  },
  {
    id: "timeline",
    text: "The timeline keeps 90 days: backups, tunnels, hosts down and up, sign-ins and changes.",
    picture: "timeline",
    label: "Open the timeline",
    href: "/timeline",
    fits: (s) => !!s.hosts?.length || !!s.apps?.length,
  },
  {
    id: "cluster-forward",
    text: "A service in an EKS cluster can have a port here too. ferrybox keeps kubectl port-forward running.",
    picture: "clusters",
    label: "Open clusters",
    href: "/aws/clusters",
    fits: (s) => !!s.aws?.length,
    used: (s) => !!s.forwards?.some((f) => f.via === "kubectl"),
  },
  {
    id: "aws-keys",
    text: "AWS keys in plain ~/.aws/credentials can move into the Keychain. The AWS CLI still finds them.",
    picture: "aws",
    label: "Open sessions",
    href: "/aws/sessions",
    fits: (s) => !!s.aws?.some((p) => p.kind === "keys"),
  },
  {
    id: "aws-undo",
    text: "AWS history can take back a change that ferrybox made to ~/.aws/config.",
    picture: "aws",
    label: "Open history",
    href: "/aws/history",
    fits: (s) => !!s.aws?.length,
  },
]

export const tipsFor = (s: TipSources): Tip[] => tips.filter((t) => t.fits(s) && !t.used?.(s))

// TipAt is where the reader is in the list: the tip they last saw, and the
// day they saw it.
export type TipAt = { id: string; day: string }

const order = (id: string) => tips.findIndex((t) => t.id === id)

// tipAfter is the next of list after the tip with id, in the order of tips
// and round again; id may be one that no longer fits.
export const tipAfter = (list: Tip[], id: string | undefined): Tip | undefined => (id === undefined ? list[0] : (list.find((t) => order(t.id) > order(id)) ?? list[0]))

// tipToday stays the same for a day; a new day, or one that is in use now,
// brings the next.
export function tipToday(list: Tip[], at: TipAt | undefined, day: string): Tip | undefined {
  const same = list.find((t) => t.id === at?.id)
  return same && at?.day === day ? same : tipAfter(list, at?.id)
}
