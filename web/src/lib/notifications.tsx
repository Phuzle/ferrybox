import * as React from "react"

import { runAction } from "@/lib/actions"
import { queryCache } from "@/lib/query"
import { answer, type Show } from "@/lib/show"
import { useQuery } from "@/lib/use-query"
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
  // read marks one read; say: with a toast (the Mark read button, not
  // opening it).
  read: (id: number, say?: boolean) => void
  dismiss: (id: number) => void
  readAll: () => void
  dismissAll: () => void
}

const Ctx = React.createContext<Store | null>(null)

// The query cache's key for the open notifications (a GET of it).
export const notificationsKey = "/v1/notifications?limit=50"

// NotificationsProvider keeps the open notifications in the query cache:
// loaded once, then asked again whenever the daemon's stream (T-45) says
// something happened. onEvent sees each new or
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
  const { data: list, error } = useQuery<NotificationList>(notificationsKey)
  const [last, setLast] = React.useState<Notification>()
  const onEventRef = React.useRef(onEvent)
  const onChangeRef = React.useRef(onChange)
  React.useEffect(() => {
    onEventRef.current = onEvent
    onChangeRef.current = onChange
  })

  const load = React.useCallback(() => queryCache.invalidate(notificationsKey), [])

  React.useEffect(() => {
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
      es.addEventListener("show", (ev) => {
        try {
          void answer(JSON.parse((ev as MessageEvent<string>).data) as Show)
        } catch {
          // not one we can read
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

  // act changes the list here at once, then on the daemon (runAction:
  // the toast, or the daemon's message), then reads it back.
  const act = React.useCallback(
    (
      call: () => Promise<void>,
      local: (l: NotificationList) => NotificationList,
      success: string | undefined,
      error: string
    ) => {
      if (queryCache.state<NotificationList>(notificationsKey).data)
        queryCache.set<NotificationList>(notificationsKey, (l) => local(l!))
      void runAction(call, { success, error, invalidate: notificationsKey })
    },
    []
  )

  const store = React.useMemo<Store>(
    () => ({
      list,
      last,
      error,
      read: (id, say) =>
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
          }),
          say ? "Marked read" : undefined,
          "Could not mark the notification read"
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
          }),
          "Dismissed the notification",
          "Could not dismiss the notification"
        ),
      readAll: () =>
        act(
          api.readAllNotifications,
          (l) => ({
            notifications: l.notifications.map((n) => ({ ...n, read: true })),
            unread: 0,
          }),
          "Marked every notification read",
          "Could not mark the notifications read"
        ),
      dismissAll: () =>
        act(
          api.dismissAllNotifications,
          () => ({ notifications: [], unread: 0 }),
          "Dismissed every notification",
          "Could not dismiss the notifications"
        ),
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
