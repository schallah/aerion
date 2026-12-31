// Recipients for "write email" from the contacts pane. The host opens its
// composer with them; nothing is sent until the user does so there.

// @ts-ignore - wailsjs bindings
import { Contacts_ListAddressbookContacts as ListAddressbookContacts } from '$wailsjs/go/app/App'
// @ts-ignore - wailsjs bindings
import type { v1 } from '$wailsjs/go/models'

export interface Recipient {
  name: string
  address: string
}

export interface ComposeRecipients {
  to?: Recipient[]
  bcc?: Recipient[]
}

export type GroupField = 'to' | 'bcc'

const PAGE_SIZE = 200

// recipientOf uses the given address of a contact, by default the primary one
// (the backend lists it first). Null when the contact has no address.
export function recipientOf(contact: v1.Contact, email = contact.emails?.[0]): Recipient | null {
  const address = email?.trim()
  if (!address) return null
  return { name: contact.name ?? '', address }
}

// groupRecipients collects one address per contact of a group, each address
// once. `skipped` counts the contacts without an address.
export async function groupRecipients(
  addressbookId: string,
  group: string,
): Promise<{ recipients: Recipient[]; skipped: number }> {
  const byAddress = new Map<string, Recipient>()
  let skipped = 0
  let offset = 0
  for (;;) {
    const page = await ListAddressbookContacts(addressbookId, group, '', PAGE_SIZE, offset)
    for (const contact of page?.contacts ?? []) {
      const recipient = recipientOf(contact)
      if (!recipient) {
        skipped++
        continue
      }
      const key = recipient.address.toLowerCase()
      if (!byAddress.has(key)) byAddress.set(key, recipient)
    }
    if (!page?.hasMore) return { recipients: [...byAddress.values()], skipped }
    offset = page.nextOffset
  }
}
