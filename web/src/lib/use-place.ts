import * as React from "react"

import { placeAt, type Place } from "@/lib/docker-api"

// PlaceContext is the place the Docker pages show; App sets it from the
// address, and mounts them anew for another one.
export const PlaceContext = React.createContext("")

// usePlace is that place, with its keys, its calls and its links. What a
// component began there stays there, also when the page has gone on.
export const usePlace = (): Place => placeAt(React.useContext(PlaceContext))
