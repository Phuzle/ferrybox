import * as React from "react"

import {
  api,
  notificationStreamURL,
  type DaemonChange,
  type Notification,
  type NotificationList,
} from "@/lib/api"

type Store = {
  list?: NotificationList
  // last is the latest notification from the stream, so pages can reload
  // what it is about.
  last?: Notification
  error?: Error
  read: (id: number) => void
  dismiss: (id: number) => void
  readAll: () => void
  dismissAll: () => void
}

const Ctx = React.createContext<Store | null>(null)

// NotificationsProvider keeps the open notifications: loaded once, then kept
// up to date from the daemon's stream (T-45). onEvent sees each new or
// updated notification as it arrives (the toasts); onChange each change
// event (what to ask the daemon again for).
export function NotificationsProvider({
  onEvent,
  onChange,
  children,
}: {
  onEvent?: (n: Notification) => void
  onChange?: (c: DaemonChange) => void
  children: React.ReactNode
}) {
  const [list, setList] = React.useState<NotificationList>()
  const [error, setError] = React.useState<Error>()
  const [last, setLast] = React.useState<Notification>()
  const onEventRef = React.useRef(onEvent)
  const onChangeRef = React.useRef(onChange)
  React.useEffect(() => {
    onEventRef.current = onEvent
    onChangeRef.current = onChange
  })

  const load = React.useCallback(() => {
    api.notifications().then(
      (l) => {
        setList(l)
        setError(undefined)
      },
      (e: Error) => setError(e)
    )
  }, [])

  React.useEffect(() => {
    load()
    let es: EventSource | undefined
    let retry: number | undefined
    let stopped = false
    const connect = () => {
      es = new EventSource(notificationStreamURL, { withCredentials: true })
      es.addEventListener("notification", (ev) => {
        let n: Notification
        try {
          n = JSON.parse((ev as MessageEvent<string>).data) as Notification
        } catch {
          return
        }
        onEventRef.current?.(n)
        setLast(n)
        // The unread count is the daemon's to know: ask again.
        load()
      })
      es.addEventListener("change", (ev) => {
        try {
          onChangeRef.current?.(
            JSON.parse((ev as MessageEvent<string>).data) as DaemonChange
          )
        } catch {
          // not a change we can read
        }
      })
      es.onopen = () => load() // catch up on what came while away
      es.onerror = () => {
        es?.close()
        if (!stopped) retry = window.setTimeout(connect, 5000)
      }
    }
    connect()
    return () => {
      stopped = true
      window.clearTimeout(retry)
      es?.close()
    }
  }, [load])

  const act = React.useCallback(
    (
      call: () => Promise<void>,
      local: (l: NotificationList) => NotificationList
    ) => {
      setList((l) => (l ? local(l) : l))
      call().then(load, (e: Error) => {
        setError(e)
        load()
      })
    },
    [load]
  )

  const store = React.useMemo<Store>(
    () => ({
      list,
      last,
      error,
      read: (id) =>
        act(
          () => api.readNotification(id),
          (l) => ({
            notifications: l.notifications.map((n) =>
              n.id === id ? { ...n, read: true } : n
            ),
            unread: Math.max(
              0,
              l.unread -
                (l.notifications.some((n) => n.id === id && !n.read) ? 1 : 0)
            ),
          })
        ),
      dismiss: (id) =>
        act(
          () => api.dismissNotification(id),
          (l) => ({
            notifications: l.notifications.filter((n) => n.id !== id),
            unread: Math.max(
              0,
              l.unread -
                (l.notifications.some((n) => n.id === id && !n.read) ? 1 : 0)
            ),
          })
        ),
      readAll: () =>
        act(api.readAllNotifications, (l) => ({
          notifications: l.notifications.map((n) => ({ ...n, read: true })),
          unread: 0,
        })),
      dismissAll: () =>
        act(api.dismissAllNotifications, () => ({
          notifications: [],
          unread: 0,
        })),
    }),
    [list, last, error, act]
  )

  return <Ctx.Provider value={store}>{children}</Ctx.Provider>
}

export function useNotifications(): Store {
  const s = React.useContext(Ctx)
  if (!s) throw new Error("useNotifications outside NotificationsProvider")
  return s
}
