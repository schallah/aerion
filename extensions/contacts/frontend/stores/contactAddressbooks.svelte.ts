// CardDAV addressbooks with their contact groups, as the sidebar shows them.
// Visibility and collapsed state live in the extension's own database, so they
// survive a restart. Both are display-only and never affect syncing.

// @ts-ignore - wailsjs bindings
import {
  Contacts_ListAddressbookViews as ListAddressbookViews,
  Contacts_SetAddressbookView as SetAddressbookView,
} from '$wailsjs/go/app/App'
// @ts-ignore - wailsjs bindings
import type { backend } from '$wailsjs/go/models'

let books = $state<backend.AddressbookView[]>([])
let loaded = $state(false)

async function load(): Promise<void> {
  try {
    books = (await ListAddressbookViews()) || []
    loaded = true
  } catch (err) {
    console.error('Failed to load addressbooks:', err)
  }
}

function find(id: string): backend.AddressbookView | undefined {
  return books.find(b => b.id === id)
}

// Applied right away so the checkbox reacts at once; reloaded if saving fails.
async function save(id: string, change: { hidden?: boolean; groupsCollapsed?: boolean }): Promise<void> {
  const book = find(id)
  if (!book) return
  const next = { hidden: book.hidden, groupsCollapsed: book.groupsCollapsed, ...change }
  books = books.map(b => (b.id === id ? ({ ...b, ...next } as backend.AddressbookView) : b))
  try {
    await SetAddressbookView(id, next.hidden, next.groupsCollapsed)
  } catch (err) {
    await load()
    throw err
  }
}

export const contactAddressbooks = {
  get books(): backend.AddressbookView[] {
    return books
  },
  get loaded(): boolean {
    return loaded
  },
  load,
  find,
  save,
}
