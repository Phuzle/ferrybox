import * as React from "react"
import { FolderUpIcon, SendIcon, XIcon } from "lucide-react"
import { toast } from "sonner"

import { ActivityActions, ActivityStateBadge, useActivityList } from "@/components/activity"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/components/ui/item"
import { Separator } from "@/components/ui/separator"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { errorMessage, runAction } from "@/lib/actions"
import { activityKeys, isFinished, sortActivity } from "@/lib/activity"
import {
  addDropFiles,
  dropApi,
  dropInvalidations,
  dropKeys,
  dropsOf,
  filesProblem,
  folderProblem,
  sizeText,
  totalSize,
  type DropFile,
  type DropInfo,
} from "@/lib/drop"
import { plural, sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"
import { Link } from "@/lib/router"
import { useQuery } from "@/lib/use-query"
import { cn } from "@/lib/utils"

// HostDrop is the host page's Drop section: choose or drag files, send
// them to a folder on the host, and follow the drops in Activity.
export function HostDrop({ host }: { host: string }) {
  const info = useQuery<DropInfo>(dropKeys.info(host))
  return (
    <section className="flex flex-col gap-3" aria-label="Drop files">
      <h2 className="text-lg font-semibold tracking-tight">Drop files</h2>
      <Separator />
      {info.data ? (
        <DropForm host={host} info={info.data} />
      ) : info.error ? (
        <p className="text-sm text-muted-foreground">The drop folder could not be read: {errorMessage(info.error)}</p>
      ) : (
        <Skeleton className="h-32 w-full" />
      )}
      <HostDrops host={host} />
    </section>
  )
}

function DropForm({ host, info }: { host: string; info: DropInfo }) {
  const [files, setFiles] = React.useState<DropFile[]>([])
  // The folder as typed; undefined is the host's drop folder.
  const [typed, setTyped] = React.useState<string>()
  const [save, setSave] = React.useState(false)
  const [over, setOver] = React.useState(false)
  const [sending, setSending] = React.useState(false)
  const input = React.useRef<HTMLInputElement>(null)

  const folder = (typed ?? info.folder).trim()
  const badFolder = folderProblem(folder)
  const badFiles = filesProblem(files, info)
  const changed = folder !== info.folder

  const add = (list: File[]) => {
    if (list.length > 0) setFiles((have) => addDropFiles(have, list))
  }
  const onDrop = (e: React.DragEvent) => {
    e.preventDefault()
    setOver(false)
    if (sending) return
    const items = Array.from(e.dataTransfer.items).filter((i) => i.kind === "file")
    const isFolder = items.map((i) => i.webkitGetAsEntry()?.isDirectory ?? false)
    if (isFolder.includes(true))
      toast.error("Folders are not sent from here", { description: `Pack it into one file first, or use fbx drop ${host} folder.` })
    add(items.flatMap((i, n) => (isFolder[n] ? [] : (i.getAsFile() ?? []))))
  }

  const send = async () => {
    setSending(true)
    // The drop shows in Activity as soon as the daemon reads it.
    const soon = window.setTimeout(() => queryCache.invalidate(activityKeys.list), 300)
    const r = await runAction(() => dropApi.send(host, files, folder, save && changed), {
      loading: `Uploading ${plural(files.length, "file")}…`,
      success: (d) => ({ title: `Sending ${plural(d.files, "file")} to ${host}`, description: `To ${d.folder}. Activity shows how it goes.` }),
      error: `Could not send to ${host}`,
      invalidate: dropInvalidations(host),
    })
    window.clearTimeout(soon)
    setSending(false)
    if (!r.ok) return
    setFiles([])
    setSave(false)
  }

  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        void send()
      }}
    >
      <button
        type="button"
        disabled={sending}
        onClick={() => input.current?.click()}
        onDragOver={(e) => {
          e.preventDefault()
          setOver(true)
        }}
        onDragLeave={() => setOver(false)}
        onDrop={onDrop}
        className={cn(
          "flex flex-col items-center gap-2 rounded-lg border border-dashed p-6 text-sm text-muted-foreground outline-none hover:bg-muted/50 focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50",
          over && "border-primary bg-muted"
        )}
      >
        <FolderUpIcon className="size-5" />
        <span>
          Drag files here, or <span className="font-medium text-foreground underline underline-offset-4">choose files</span>
        </span>
        <span className="text-xs">
          Up to {info.max_files} files, {sizeText(info.max_bytes)} together. Nothing on {host} is overwritten.
        </span>
      </button>
      <input
        ref={input}
        type="file"
        multiple
        className="hidden"
        aria-label="Files to send"
        onChange={(e) => {
          add(Array.from(e.target.files ?? []))
          e.target.value = ""
        }}
      />
      {files.length > 0 && (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name on {host}</TableHead>
                <TableHead>Size</TableHead>
                <TableHead>
                  <span className="sr-only">Remove</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {files.map((f) => (
                <TableRow key={f.name}>
                  <TableCell className="whitespace-normal">
                    <span className="break-all">{f.name}</span>
                    {f.name !== f.file.name && <span className="block text-xs text-muted-foreground">Renamed for {host}</span>}
                  </TableCell>
                  <TableCell className="text-muted-foreground">{sizeText(f.file.size)}</TableCell>
                  <TableCell className="text-right">
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label={`Leave out ${f.name}`}
                      disabled={sending}
                      onClick={() => setFiles((have) => have.filter((x) => x !== f))}
                    >
                      <XIcon />
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          {badFiles && <FieldError>{badFiles}</FieldError>}
        </>
      )}
      <Field data-invalid={badFolder ? true : undefined}>
        <FieldLabel htmlFor="drop-folder">Folder on {host}</FieldLabel>
        <Input
          id="drop-folder"
          className="font-mono"
          value={typed ?? info.folder}
          onChange={(e) => setTyped(e.target.value)}
          disabled={sending}
          aria-invalid={badFolder ? true : undefined}
          autoComplete="off"
          spellCheck={false}
        />
        {badFolder ? <FieldError>{badFolder}</FieldError> : <FieldDescription>It is made if it is not there.</FieldDescription>}
      </Field>
      {changed && !badFolder && (
        <Field orientation="horizontal">
          <Checkbox id="drop-save" checked={save} onCheckedChange={(v) => setSave(v === true)} disabled={sending} />
          <FieldLabel htmlFor="drop-save" className="font-normal">
            Use this folder for {host} from now on
          </FieldLabel>
        </Field>
      )}
      <div>
        <Button type="submit" disabled={sending || files.length === 0 || !!badFolder || !!badFiles}>
          {sending ? <Spinner data-icon="inline-start" /> : <SendIcon data-icon="inline-start" />}
          {files.length > 0 ? `Send ${plural(files.length, "file")} (${sizeText(totalSize(files))})` : "Send"}
        </Button>
      </div>
    </form>
  )
}

// HostDrops are the host's drops that run or ended lately, from Activity,
// with a toast when one ends while the page is open.
function HostDrops({ host }: { host: string }) {
  const list = useActivityList(false)
  const drops = sortActivity(dropsOf(list.data?.items, host))
  const running = React.useRef(new Set<string>())
  React.useEffect(() => {
    for (const d of dropsOf(list.data?.items, host)) {
      if (!isFinished(d.state)) running.current.add(d.id)
      else if (running.current.delete(d.id)) {
        if (d.state === "done") toast.success(sentence(d.detail ?? d.title))
        else if (d.state === "failed") toast.error(`${d.title} failed`, { description: d.detail && sentence(d.detail) })
      }
    }
  }, [list.data, host])
  if (drops.length === 0) return null
  return (
    <ItemGroup className="gap-2" aria-label="Drops">
      {drops.map((d) => (
        <Item key={d.id} size="sm" variant="outline" className="flex-nowrap items-start">
          <ItemContent className="min-w-0">
            <ItemTitle className="w-full">
              <span className="truncate">{d.title}</span>
              <ActivityStateBadge state={d.state} />
            </ItemTitle>
            {d.detail && <ItemDescription className="break-words">{sentence(d.detail)}</ItemDescription>}
          </ItemContent>
          <ItemActions className="shrink-0">
            {d.state === "waiting" && (
              <Button size="sm" variant="outline" asChild>
                <Link href="/">Answer</Link>
              </Button>
            )}
            <ActivityActions item={d} onOpenSignIn={() => {}} />
          </ItemActions>
        </Item>
      ))}
    </ItemGroup>
  )
}
