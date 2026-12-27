import activity from "./activity"
import { busy, many, nohistory } from "./busy"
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
import monitoring from "./monitoring"
import nokubectl from "./nokubectl"
import nopassword from "./nopassword"
import noplugin from "./noplugin"
import nothere from "./nothere"
import pulls from "./pulls"
import rotation from "./rotation"
import servers from "./servers"
import setup from "./setup"
import slow from "./slow"
import ssodelete from "./ssodelete"
import { five, newuser, one, started, unchecked } from "./started"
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
  nopassword,
  nothere,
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
  setup,
  servers,
  monitoring,
  busy,
  many,
  nohistory,
  newuser,
  started,
  unchecked,
  one,
  five,
}
