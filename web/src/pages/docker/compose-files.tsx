// The files of a project: the compose file, its .env, and others beside it.
// Each can be pasted, dropped or chosen.

import * as React from "react"
import { FilePlusIcon, FileUpIcon, XIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { envFile, mainFile, takeFiles, textOf, withFile, type Problem, type TextFile } from "@/lib/docker-compose"
import { cn } from "@/lib/utils"

const example = `services:
  web:
    image: nginx:alpine
    ports: ["8080:80"]
  db:
    image: postgres:17
    environment:
      POSTGRES_PASSWORD: \${DB_PASSWORD}`

export type Place = { file: string; line?: number }

type Props = {
  files: TextFile[]
  // at is the file that is shown, and a line to go to.
  at: Place
  problems: Problem[]
  onFiles: (files: TextFile[]) => void
  onAt: (at: Place) => void
}

export function ComposeFiles({ files, at, problems, onFiles, onAt }: Props) {
  const id = React.useId()
  const [over, setOver] = React.useState(false)
  const [said, setSaid] = React.useState<string>()
  const name = files.some((f) => f.name === at.file) ? at.file : mainFile
  const text = textOf(files, name)
  const bad = problems.filter((p) => (p.file || mainFile) === name && p.line).map((p) => p.line!)
  const hasBad = (file: string) => problems.some((p) => (p.file || mainFile) === file)

  const take = async (list: File[]) => {
    if (!list.length) return
    const got = await takeFiles(files, list)
    setSaid(got.problem)
    onFiles(got.files)
    if (got.open) onAt({ file: got.open })
  }
  const remove = (file: string) => {
    onFiles(files.filter((f) => f.name !== file))
    onAt({ file: mainFile })
    document.getElementById(`${id}-text`)?.focus()
  }
  return (
    <div
      className="flex min-w-0 flex-col gap-2"
      onDragOver={(e) => {
        if (!e.dataTransfer.types.includes("Files")) return
        e.preventDefault()
        setOver(true)
      }}
      onDragLeave={(e) => !e.currentTarget.contains(e.relatedTarget as Node | null) && setOver(false)}
      onDrop={(e) => {
        if (!e.dataTransfer.files.length) return
        e.preventDefault()
        setOver(false)
        void take([...e.dataTransfer.files])
      }}
    >
      <div className="flex flex-wrap items-center gap-1">
        <div role="group" aria-label="Files of the project" className="flex min-w-0 flex-wrap items-center gap-1">
          {files.map((f) => (
            <span key={f.name} className={cn("flex h-7 min-w-0 items-center rounded-md", f.name === name && "bg-secondary")}>
              <button
                type="button"
                aria-pressed={f.name === name}
                onClick={() => onAt({ file: f.name })}
                className={cn("h-full min-w-0 truncate rounded-md px-2 font-mono text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring", f.name === name ? "text-foreground" : "text-muted-foreground hover:text-foreground", hasBad(f.name) && "text-bad-text")}
              >
                {f.name}
              </button>
              {f.name === name && f.name !== mainFile && (
                <button type="button" aria-label={`Take ${f.name} out`} onClick={() => remove(f.name)} className="mr-1 rounded p-0.5 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">
                  <XIcon className="size-3.5" />
                </button>
              )}
            </span>
          ))}
          {!files.some((f) => f.name === envFile) && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="text-muted-foreground"
              onClick={() => {
                onFiles(withFile(files, { name: envFile, text: "" }))
                onAt({ file: envFile })
                requestAnimationFrame(() => document.getElementById(`${id}-text`)?.focus())
              }}
            >
              <FilePlusIcon data-icon="inline-start" />
              Add .env
            </Button>
          )}
        </div>
        <ChooseFiles multiple className="ml-auto" onFiles={(l) => void take(l)}>
          Choose files
        </ChooseFiles>
      </div>
      <div className="relative">
        <CodeArea
          key={name}
          id={`${id}-text`}
          label={name === mainFile ? "Compose file" : name}
          text={text}
          bad={bad}
          go={at}
          placeholder={name === mainFile ? example : name === envFile ? "DB_PASSWORD=…\nTAG=1.4" : ""}
          onText={(t) => onFiles(withFile(files, { name, text: t }))}
        />
        {over && (
          <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center gap-2 rounded-lg border-2 border-dashed border-primary bg-background/90 text-muted-foreground">
            <FileUpIcon className="size-6" />
            Drop the compose file here, and the files it needs
          </div>
        )}
      </div>
      {said && (
        <p role="alert" className="wrap-anywhere text-bad-text">
          {said}
        </p>
      )}
    </div>
  )
}

export function ChooseFiles({ multiple, className, disabled, onFiles, children }: { multiple?: boolean; className?: string; disabled?: boolean; onFiles: (list: File[]) => void; children: React.ReactNode }) {
  const input = React.useRef<HTMLInputElement>(null)
  return (
    <>
      <Button type="button" variant="outline" size="sm" className={className} disabled={disabled} onClick={() => input.current?.click()}>
        <FileUpIcon data-icon="inline-start" />
        {children}
      </Button>
      <input
        ref={input}
        type="file"
        multiple={multiple}
        className="hidden"
        aria-label={typeof children === "string" ? children : "Choose files"}
        onChange={(e) => {
          onFiles([...(e.target.files ?? [])])
          e.target.value = ""
        }}
      />
    </>
  )
}

// CodeArea is a text area with line numbers: what is wrong is said by line.
function CodeArea({ id, label, text, bad, go, placeholder, onText }: { id: string; label: string; text: string; bad: number[]; go: Place; placeholder: string; onText: (t: string) => void }) {
  const area = React.useRef<HTMLTextAreaElement>(null)
  const gutter = React.useRef<HTMLDivElement>(null)
  const count = (text || placeholder).split("\n").length
  React.useEffect(() => {
    const a = area.current
    const line = go.line
    if (!a || !line) return
    const lines = a.value.split("\n")
    const from = lines.slice(0, line - 1).reduce((n, l) => n + l.length + 1, 0)
    a.focus({ preventScroll: true })
    a.setSelectionRange(from, from + (lines[line - 1]?.length ?? 0))
    const high = parseFloat(getComputedStyle(a).lineHeight) || 20
    a.scrollTop = Math.max(0, (line - 4) * high)
    a.scrollIntoView({ block: "nearest" })
  }, [go])
  return (
    <div className="flex h-72 min-w-0 overflow-hidden rounded-lg border border-input bg-transparent font-mono text-base leading-6 focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/50 max-sm:h-[45svh] md:text-[0.8125rem] md:leading-5 dark:bg-input/30">
      <div ref={gutter} aria-hidden className="shrink-0 overflow-hidden border-r bg-muted/30 py-2 pr-2 pl-3 text-right text-muted-foreground/70 tabular-nums select-none">
        {Array.from({ length: count }, (_, i) => (
          <div key={i} className={cn(bad.includes(i + 1) && "font-medium text-bad-text")}>
            {i + 1}
          </div>
        ))}
        {/* The scroll bar of the text takes room at its end. */}
        <div className="h-6" />
      </div>
      <textarea
        ref={area}
        id={id}
        aria-label={label}
        aria-invalid={bad.length > 0 || undefined}
        autoFocus
        wrap="off"
        autoComplete="off"
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        placeholder={placeholder}
        value={text}
        onChange={(e) => onText(e.target.value)}
        onScroll={(e) => {
          if (gutter.current) gutter.current.scrollTop = e.currentTarget.scrollTop
        }}
        className="min-w-0 flex-1 resize-none overflow-auto bg-transparent px-3 py-2 whitespace-pre outline-none placeholder:text-muted-foreground/60"
      />
    </div>
  )
}
