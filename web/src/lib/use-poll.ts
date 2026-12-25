// Poll is a query (lib/use-query.ts) as the shell hands it to its parts.
export type Poll<T> = {
  data?: T
  error?: Error
  loading: boolean
  refresh: () => Promise<unknown>
}
