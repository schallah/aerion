// Where new recipients are saved: only locally, or in a CardDAV addressbook.

// @ts-ignore - wailsjs bindings
import {
  Contacts_GetCollectTarget as GetCollectTarget,
  Contacts_SetCollectTarget as SetCollectTarget,
} from '$wailsjs/go/app/App'
// @ts-ignore - wailsjs bindings
import type { backend } from '$wailsjs/go/models'

let target = $state<backend.CollectTarget>({ addressbookId: '', pending: 0, lastError: '' })

async function load(): Promise<void> {
  try {
    target = await GetCollectTarget()
  } catch (err) {
    console.error('Failed to load the target for new recipients:', err)
  }
}

async function save(addressbookId: string): Promise<void> {
  try {
    await SetCollectTarget(addressbookId)
  } finally {
    await load()
  }
}

// Called at app start, not only when the settings open: the first call starts
// the backend service that moves new recipients. No-op while the extension is
// disabled.
void load()

export const contactCollect = {
  get target(): backend.CollectTarget {
    return target
  },
  load,
  save,
}
