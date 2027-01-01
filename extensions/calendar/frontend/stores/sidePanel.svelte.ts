// State of the calendar side panel next to the mail viewer (SidePanel.svelte).
// Lives at module level because the panel unmounts whenever an extension takes
// over the pane, and the picked day should still be there on return. Open and
// width persist via localStorage, like calendarSettings.

import { logger } from '$extensions/calendar/frontend/lib/logger'

const STORAGE_KEY_ENABLED = 'aerion:calendar:sidePanelEnabled'
const STORAGE_KEY_OPEN  = 'aerion:calendar:sidePanelOpen'
const STORAGE_KEY_WIDTH = 'aerion:calendar:sidePanelWidth'

export const SIDE_PANEL_MIN = 220
export const SIDE_PANEL_MAX = 420
const SIDE_PANEL_DEFAULT = 280

function read(key: string): string | null {
  try {
    return window.localStorage.getItem(key)
  } catch (err) {
    logger.warn(`sidePanel: localStorage read failed: ${err}`)
    return null
  }
}

function write(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value)
  } catch (err) {
    logger.warn(`sidePanel: localStorage write failed: ${err}`)
  }
}

function clampWidth(px: number, max: number): number {
  return Math.round(Math.max(SIDE_PANEL_MIN, Math.min(SIDE_PANEL_MAX, max, px)))
}

let enabled = $state(read(STORAGE_KEY_ENABLED) !== 'false')
let open = $state(read(STORAGE_KEY_OPEN) !== 'false')
let width = $state(clampWidth(Number(read(STORAGE_KEY_WIDTH)) || SIDE_PANEL_DEFAULT, SIDE_PANEL_MAX))
// null = follow today, so an app left running overnight moves on by itself
let pickedDay = $state<Date | null>(null)

export const sidePanel = {
  /** Switched on in the calendar settings. Off hides the narrow bar as well. */
  get enabled() { return enabled },
  get open() { return open },
  get width() { return width },
  get pickedDay() { return pickedDay },

  setEnabled(value: boolean) {
    enabled = value
    write(STORAGE_KEY_ENABLED, String(value))
  },

  setOpen(value: boolean) {
    open = value
    write(STORAGE_KEY_OPEN, String(value))
  },

  /** Live width while dragging; saveWidth() persists it at the end. */
  setWidth(px: number, max: number = SIDE_PANEL_MAX) {
    width = clampWidth(px, max)
  },

  saveWidth() {
    write(STORAGE_KEY_WIDTH, String(width))
  },

  pickDay(day: Date | null) {
    pickedDay = day
  },
}
