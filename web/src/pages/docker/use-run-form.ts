// What is typed in "Run a container", what is wrong with it, and what of
// that is said already.

import * as React from "react"

import { copyText } from "@/lib/actions"
import { nameList } from "@/lib/docker"
import type { ContainerDetail } from "@/lib/docker-api"
import { readRunCommand, writeRunCommand, type RunCommand } from "@/lib/docker-run-command"
import { emptyDraft, fill, fromCommand, fromContainer, nameFor, problemsOf, specOf, withoutSecrets, type Draft, type Filled, type Here } from "@/lib/docker-run-draft"
import type { RunForm } from "@/pages/docker/run-fields"

// behindFold: this problem is about something behind "More options".
const behindFold = (key: string) => !["image", "name"].includes(key) && !/-(host|inside)$/.test(key)

export function useRunForm(here: Here, model: ContainerDetail | undefined) {
  const id = React.useId()
  const [draft, setDraft] = React.useState<Draft>(() => (model ? fromContainer(model, model.setup ?? undefined, here) : emptyDraft))
  // The image the form goes by: not each letter while it is typed.
  const [look, setLook] = React.useState(draft.image)
  const [pasted, setPasted] = React.useState<RunCommand>()
  const [unread, setUnread] = React.useState<string>()
  const [more, setMore] = React.useState(() => draft.env.some((e) => e.missing))
  const [touched, setTouched] = React.useState(false)
  const [tried, setTried] = React.useState(false)
  const [left, setLeft] = React.useState<string[]>([])
  const timer = React.useRef<number>(undefined)
  React.useEffect(() => () => window.clearTimeout(timer.current), [])

  const d = fill(draft, look, here)
  const problems = problemsOf(d, here)
  const set = (change: Partial<Draft>) => {
    setDraft((o) => ({ ...o, ...change }))
    setTouched(true)
  }
  const focus = (key: string) => void window.requestAnimationFrame(() => document.getElementById(`${id}-${key}`)?.focus())
  const f: RunForm = {
    id,
    d,
    here,
    set,
    problem: (key) => {
      const p = problems[key]
      return p && (tried || (left.includes(key) && !p.empty)) ? p.text : undefined
    },
    leave: (key) => !left.includes(key) && setLeft([...left, key]),
    focus,
  }

  // readImage takes what is in the image field as a command, if it is one.
  const readImage = (text: string): boolean => {
    const c = readRunCommand(text)
    if (!c) return false
    window.clearTimeout(timer.current)
    setTouched(true)
    if ("error" in c) {
      setDraft({ ...draft, image: text.replace(/\s*\n\s*/g, " ") })
      setUnread(c.error)
      return true
    }
    const next = fromCommand(c, here)
    const wrong = Object.keys(problemsOf(fill(next, next.image, here), here))
    setDraft(next)
    setLook(next.image)
    setPasted(c)
    setUnread(undefined)
    setTried(false)
    setLeft(wrong)
    setMore(next.env.some((e) => e.missing) || c.envFiles.length > 0 || wrong.some(behindFold))
    return true
  }

  // checked is the form when nothing is wrong with it; else it shows what is.
  const checked = (): Filled | undefined => {
    if (readImage(draft.image)) return undefined
    const image = draft.image.trim()
    const now = fill(draft, image, here)
    const wrong = Object.keys(problemsOf(now, here))
    setLook(image)
    if (!wrong.length) return now
    setTried(true)
    if (wrong.some(behindFold)) setMore(true)
    window.requestAnimationFrame(() => document.querySelector<HTMLElement>(`#${CSS.escape(id)}-form [aria-invalid=true]`)?.focus())
    return undefined
  }

  return {
    ...f,
    f,
    draft,
    look,
    pasted,
    unread,
    more,
    setMore,
    touched,
    // The name it gets, and the one it gets when none is typed.
    name: d.name.trim() || nameFor(d.image.trim(), here, d.base),
    ownName: look && nameFor(look, here, d.base),
    imageFine: !!look && draft.image.trim() === look && !problems.image,
    readImage,
    checked,
    typeImage: (image: string) => {
      set({ image })
      setUnread(undefined)
      window.clearTimeout(timer.current)
      timer.current = window.setTimeout(() => setLook(image.trim()), 400)
    },
    leaveImage: () => {
      if (readImage(draft.image)) return
      window.clearTimeout(timer.current)
      setLook(draft.image.trim())
      f.leave("image")
    },
    goOnWithoutUnsafe: () => {
      if (pasted) setPasted({ ...pasted, unsafe: [], left: [...pasted.unsafe.map((u) => u.option), ...pasted.left] })
      focus("name")
    },
    copy: () => {
      const now = checked()
      if (!now) return
      const { spec, left } = withoutSecrets(specOf(now, here))
      void copyText(writeRunCommand(spec), left.length ? `the command, without the value of ${nameList(left)}` : "the command")
    },
  }
}

export type RunFormState = ReturnType<typeof useRunForm>
