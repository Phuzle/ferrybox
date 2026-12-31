// Where an app's code is: a repo with gh's sign-in, a folder on this Mac or
// any git address. New app and an app's Settings pick it here; the daemon
// reads it (part 12) and says what is wrong with it.

import * as React from "react"
import { FolderIcon, GitBranchIcon, LinkIcon, ShieldCheckIcon } from "lucide-react"

import { Failed, Reading, Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"
import { isLocked, type App, type CodeVia, type SourceRef } from "@/pages/apps/api"
import { Choice } from "@/pages/apps/bits"
import { codeApi, codeKeys, type GitHubApp, type Repo } from "@/pages/apps/code-api"
import { UnlockRun } from "@/pages/docker/run-progress"

export type CodeDraft = { via?: CodeVia; repo: string; folder: string; url: string; branch: string }

export const noCode: CodeDraft = { repo: "", folder: "", url: "", branch: "" }

const vias: { id: CodeVia; name: string; what: string; icon: typeof LinkIcon }[] = [
  { id: "gh", name: "GitHub, with gh", what: "Uses the GitHub CLI's sign-in on this Mac. Nothing new to set up.", icon: GitBranchIcon },
  { id: "folder", name: "A folder on this Mac", what: "Any folder with git. Takes what is committed, never unsaved changes.", icon: FolderIcon },
  { id: "app", name: "GitHub App", what: "ferrybox's own app: repos you pick, commit statuses, works without gh.", icon: ShieldCheckIcon },
  { id: "git", name: "Git address", what: "Any host: over ssh with your keys, or a public repo over https.", icon: LinkIcon },
]

// where is the draft's repo, folder or address: only the picked way's.
const where = (d: CodeDraft) => (d.via === "gh" || d.via === "app" ? d.repo : d.via === "folder" ? d.folder : d.via === "git" ? d.url : "").trim()

export const codeReady = (d: CodeDraft) => !!where(d)

export function codeRef(d: CodeDraft): SourceRef {
  const branch = d.branch.trim() || undefined
  const key = d.via === "folder" ? "folder" : d.via === "git" ? "url" : "repo"
  return { kind: "code", via: d.via, [key]: where(d), branch }
}

export const codeDraft = (s: SourceRef): CodeDraft => ({ via: s.via, repo: s.repo ?? "", folder: s.folder ?? "", url: s.url ?? "", branch: s.branch ?? "" })

// codeName is the repo's or folder's own name, to call the app by.
export const codeName = (d: CodeDraft) =>
  where(d)
    .replace(/\/+$/, "")
    .split(/[/:]/)
    .pop()!
    .replace(/\.git$/, "") || "app"

export function CodePicker({ d, onChange }: { d: CodeDraft; onChange: (d: CodeDraft) => void }) {
  const set = (x: Partial<CodeDraft>) => onChange({ ...d, ...x })
  return (
    <>
      <Section title="Where the code is" plain>
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
          {vias.map((v) => (
            <Choice key={v.id} on={d.via === v.id} onPick={() => set({ via: v.id, repo: "" })}>
              <v.icon className="mt-0.5 size-5 shrink-0 text-muted-foreground" aria-hidden />
              <span className="min-w-0">
                <span className="block font-medium">{v.name}</span>
                <span className="block text-muted-foreground">{v.what}</span>
              </span>
            </Choice>
          ))}
        </div>
      </Section>
      {d.via && (
        <FieldGroup className="max-w-xl">
          {d.via === "gh" && <Repos path={codeKeys.ghRepos} picked={d.repo} onPick={(r) => set({ repo: r.repo, branch: r.branch })} />}
          {d.via === "app" && <AppRepos picked={d.repo} onPick={(r) => set({ repo: r.repo, branch: r.branch })} />}
          {d.via === "folder" && (
            <Field>
              <FieldLabel htmlFor="cfolder">Folder</FieldLabel>
              <Input id="cfolder" value={d.folder} onChange={(ev) => set({ folder: ev.target.value })} placeholder="/code/shop" className="font-mono" autoComplete="off" spellCheck={false} />
              <FieldDescription>The whole path of the repo's top folder.</FieldDescription>
            </Field>
          )}
          {d.via === "git" && (
            <Field>
              <FieldLabel htmlFor="curl">Address</FieldLabel>
              <Input id="curl" value={d.url} onChange={(ev) => set({ url: ev.target.value })} placeholder="git@git.example.com:team/shop.git" className="font-mono" autoComplete="off" spellCheck={false} />
              <FieldDescription>No password in it: a private repo is read over ssh. ferrybox can't tell a fork here, so check whose repo it is.</FieldDescription>
            </Field>
          )}
          <Field>
            <FieldLabel htmlFor="cbranch">Branch</FieldLabel>
            <Input id="cbranch" value={d.branch} onChange={(ev) => set({ branch: ev.target.value })} placeholder="The main one" className="max-w-64" autoComplete="off" spellCheck={false} />
            <FieldDescription>Only this branch is deployed, never a pull request. ferrybox takes the compose.yaml at its top, with ready images; building from code comes later.</FieldDescription>
          </Field>
        </FieldGroup>
      )}
    </>
  )
}

// AppRepos are the repos the GitHub App was given; while there is none it
// says where to make it.
function AppRepos({ picked, onPick }: { picked: string; onPick: (r: Repo) => void }) {
  const q = useQuery<GitHubApp>(codeKeys.github)
  if (q.error && !q.data) return <Failed title="Could not read the GitHub App" error={q.error} onRetry={() => void q.refresh()} />
  if (!q.data) return <Reading what="the GitHub App" rows={2} />
  if (!q.data.made || q.data.installations.length === 0)
    return (
      <div className="flex flex-col items-start gap-2">
        <p className="text-muted-foreground">{q.data.problem ?? (q.data.made ? "The GitHub App has no repos yet. Pick them on GitHub first." : "ferrybox has no GitHub App yet. It is made once, under Code and images.")}</p>
        <Button variant="outline" asChild>
          {q.data.made ? (
            <a href={q.data.install_url} target="_blank" rel="noreferrer">
              Pick repos
            </a>
          ) : (
            <Link href="/apps/code">Make the app</Link>
          )}
        </Button>
      </div>
    )
  return <Repos path={codeKeys.appRepos} picked={picked} onPick={onPick} />
}

const shown = 8

// Repos is the list to pick a repo from: those worked on last first, found
// by typing. A fork shows, and can't be picked.
export function Repos({ path, picked, onPick }: { path: string; picked: string; onPick: (r: Repo) => void }) {
  const q = useQuery<{ repos: Repo[]; more?: boolean }>(path)
  const [find, setFind] = React.useState("")
  if (q.error && !q.data) return <Failed title="Could not read the repos" error={q.error} onRetry={() => void q.refresh()} />
  if (!q.data) return <Reading what="the repos" rows={3} />
  const all = q.data.repos
  const found = all.filter((r) => r.repo.toLowerCase().includes(find.trim().toLowerCase()))
  const list = found.slice(0, shown)
  const here = all.find((r) => r.repo === picked)
  if (here && !list.includes(here)) list.unshift(here)
  return (
    <Field>
      <FieldLabel htmlFor="crepo">Repo</FieldLabel>
      <Input id="crepo" value={find} onChange={(ev) => setFind(ev.target.value)} placeholder="Type to find one" autoComplete="off" spellCheck={false} />
      <div role="group" aria-label="Repos" className="flex flex-col divide-y rounded-md border">
        {list.map((r) => (
          <button
            key={r.repo}
            type="button"
            aria-pressed={r.repo === picked}
            disabled={r.fork}
            onClick={() => onPick(r)}
            className={cn("flex min-h-11 items-center gap-3 px-3 py-2 text-left outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring disabled:text-muted-foreground disabled:hover:bg-transparent", r.repo === picked && "bg-accent")}
          >
            <span className="min-w-0 flex-1 wrap-anywhere">{r.repo}</span>
            <span className="text-sm text-muted-foreground">{r.fork ? "Fork: can't be deployed" : r.private ? "Private" : "Public"}</span>
          </button>
        ))}
        {list.length === 0 && <p className="px-3 py-3 text-muted-foreground">{all.length === 0 ? "No repos." : "No repo has that in its name."}</p>}
      </div>
      {(found.length > shown || q.data.more) && (
        <FieldDescription>
          {found.length > shown ? `${found.length - shown} more: type a part of the name.` : ""} {q.data.more ? "Only the 500 worked on last are listed; for another, use its git address." : ""}
        </FieldDescription>
      )}
    </Field>
  )
}

// ChangeSource picks another place for an app's next versions.
export function ChangeSource({ a, onClose }: { a: App; onClose: () => void }) {
  const [d, setD] = React.useState<CodeDraft>(codeDraft(a.source))
  const [busy, setBusy] = React.useState(false)
  const [locked, setLocked] = React.useState(false)
  const [problem, setProblem] = React.useState<string>()
  const save = async () => {
    setBusy(true)
    setProblem(undefined)
    const r = await runAction(() => codeApi.setSource(a.name, codeRef(d)), { success: "Saved. The next deployment takes its files from there.", error: "Could not change the source", invalidate: ["/v1/apps"], quiet: true })
    setBusy(false)
    if (r.ok) onClose()
    else if (isLocked(r.error)) setLocked(true)
    else setProblem(errorMessage(r.error))
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        {locked ? (
          <UnlockRun
            why={{ title: "Unlock to pick code", body: "ferrybox reads code with your keys and logins, so it is picked only on an unlocked page. Type the dashboard password." }}
            action="Unlock"
            onBack={() => setLocked(false)}
            onUnlocked={() => {
              setLocked(false)
              void save()
            }}
          />
        ) : (
          <>
            <DialogHeader>
              <DialogTitle>Source of {a.name}</DialogTitle>
              <DialogDescription>What runs stays. The next deployment takes its compose file from here.</DialogDescription>
            </DialogHeader>
            <CodePicker d={d} onChange={setD} />
            {problem && (
              <p role="alert" className="text-bad-text">
                {problem}
              </p>
            )}
            <DialogFooter>
              <Button variant="outline" onClick={onClose}>
                Cancel
              </Button>
              <Button disabled={busy || !codeReady(d)} onClick={() => void save()}>
                {busy && <Spinner data-icon="inline-start" />}
                Save
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
