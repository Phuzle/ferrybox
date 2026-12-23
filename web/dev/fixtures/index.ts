import activity from "./activity"
import confirm409 from "./confirm409"
import connect from "./connect"
import defaults from "./default"
import denied from "./denied"
import dev from "./dev"
import dropped from "./dropped"
import eks from "./eks"
import empty from "./empty"
import error from "./error"
import expired from "./expired"
import expiring from "./expiring"
import forwards from "./forwards"
import nokubectl from "./nokubectl"
import { busy, failing, loading, small } from "./mockup"
import noplugin from "./noplugin"
import pulls from "./pulls"
import rotation from "./rotation"
import slow from "./slow"
import ssodelete from "./ssodelete"
import sync from "./sync"
import update from "./update"
import type { FixtureFn } from "./types"

export const fixtures: Record<string, FixtureFn> = {
  default: defaults,
  dev,
  empty,
  expiring,
  expired,
  error,
  confirm409,
  slow,
  denied,
  dropped,
  noplugin,
  activity,
  update,
  ssodelete,
  forwards,
  connect,
  eks,
  nokubectl,
  sync,
  pulls,
  rotation,
  "mockup-busy": busy,
  "mockup-small": small,
  "mockup-loading": loading,
  "mockup-error": failing,
}
