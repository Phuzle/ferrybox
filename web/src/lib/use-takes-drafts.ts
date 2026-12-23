import { routeMissing } from "@/lib/aws-databases"
import { draftKeys } from "@/lib/drafts"
import { useQuery } from "@/lib/use-query"

// useTakesDrafts: this daemon can take a backup set up in the browser. An
// older one has no such route.
export const useTakesDrafts = (): boolean => !routeMissing(useQuery<unknown>(draftKeys.list).error)
