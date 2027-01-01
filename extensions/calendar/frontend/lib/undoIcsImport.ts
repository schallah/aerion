// Undo of an .ics import, shared by the success toast and the import dialog.

import { get } from 'svelte/store'
import { _ } from 'svelte-i18n'
import { toasts } from '$lib/stores/toast'
// @ts-ignore - wailsjs bindings
import { Calendar_UndoICSImport } from '$wailsjs/go/app/App.js'

// Long enough to look through the calendar before deciding.
const UNDO_TOAST_MS = 60_000

// Toasts that still offer an undo, by import ID.
const offers = new Map<string, string>()

/** Shows the success message of an import with an "Undo" action. */
export function offerIcsImportUndo(importId: string, message: string) {
  const t = get(_)
  const onClick = async () => {
    const runningId = toasts.add({ message: t('calendar.icsImport.undoRunning'), type: 'info', duration: UNDO_TOAST_MS })
    const error = await undoIcsImport(importId)
    toasts.remove(runningId)
    if (error) toasts.error(error)
  }
  offers.set(importId, toasts.add({
    message,
    type: 'success',
    duration: UNDO_TOAST_MS,
    actions: [{ label: t('calendar.icsImport.undo'), onClick: () => { void onClick() } }],
  }))
}

/** Undoes an import. Returns an error text when it could not be completed. */
export async function undoIcsImport(importId: string): Promise<string> {
  const t = get(_)
  toasts.remove(offers.get(importId) ?? '')
  offers.delete(importId)
  try {
    const res = await Calendar_UndoICSImport(importId)
    const failed = res.total - res.removed - res.edited
    if (failed > 0) {
      return t('calendar.icsImport.errorUndoPartial', {
        values: { removed: res.removed, failed, error: res.error ?? '' },
      })
    }
    toasts.success(
      res.edited > 0
        ? t('calendar.icsImport.toastUndoneEdited', { values: { removed: res.removed, edited: res.edited } })
        : t('calendar.icsImport.toastUndone', { values: { removed: res.removed } }),
    )
    return ''
  } catch (err) {
    return t('calendar.icsImport.errorUndo', { values: { error: (err as Error)?.message ?? String(err) } })
  }
}
