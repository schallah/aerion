<script lang="ts">
  import { onMount, onDestroy } from 'svelte'
  import { _ } from 'svelte-i18n'
  import ContactsSidebar from './ContactsSidebar.svelte'
  import ContactList from './ContactList.svelte'
  import ContactDetail from './ContactDetail.svelte'
  import AddContactDialog from './AddContactDialog.svelte'
  import ContactEditDialog from './ContactEditDialog.svelte'
  import ContactsSettingsDialog from './ContactsSettingsDialog.svelte'
  import PaneLayout from '$lib/components/kit/PaneLayout.svelte'
  import { contactsView, reloadContacts, selectSource, activateContact } from '$extensions/contacts/frontend/stores/contactsView.svelte'
  import { contactAddressbooks } from '$extensions/contacts/frontend/stores/contactAddressbooks.svelte'
  import { contactSourcesStore } from '$extensions/contacts/frontend/stores/contactSources.svelte'
  import { groupRecipients, recipientOf, type ComposeRecipients, type GroupField } from '$extensions/contacts/frontend/stores/composeRecipients'
  import { toasts } from '$lib/stores/toast'
  import { registerExtensionShortcut } from '$lib/stores/extensionShortcuts.svelte'
  import { KEY } from '$extensions/contacts/frontend/keyboard/shortcuts'
  // @ts-ignore - wailsjs bindings
  import { EventsOn } from '$wailsjs/runtime/runtime'
  // @ts-ignore - wailsjs bindings
  import type { v1 } from '$wailsjs/go/models'

  interface Props {
    /** Opens the host's composer with these recipients. */
    onCompose: (recipients: ComposeRecipients) => void
  }

  const { onCompose }: Props = $props()

  // Conflict events fire when a CardDAV write loses the optimistic-concurrency
  // race (server's ETag changed between read and PUT/DELETE). The Wails
  // backend has already refreshed the local cache from the server before
  // emitting — the UI just needs to toast + re-render.
  let unsubscribeConflict: (() => void) | null = null
  // Fires after any source sync lands (background scheduler, post-add, or
  // manual). reloadContacts() preserves the current selection + open detail,
  // so a background refresh doesn't disrupt the user.
  let unsubscribeChanged: (() => void) | null = null

  onMount(() => {
    reloadContacts()
    unsubscribeConflict = EventsOn('contacts:conflict', async (payload: { contactId: string; message: string }) => {
      toasts.error($_('contacts.toast.conflict'))
      await reloadContacts()
      if (payload?.contactId && contactsView.selectedContactId === payload.contactId) {
        await activateContact(payload.contactId)
      }
    })
    unsubscribeChanged = EventsOn('contacts:changed', () => {
      void contactAddressbooks.load()
      void reloadContacts()
    })
  })

  onDestroy(() => {
    if (unsubscribeConflict) unsubscribeConflict()
    if (unsubscribeChanged) unsubscribeChanged()
  })

  // A group disappears with its last contact, an addressbook when it is removed
  // from the source. Fall back to the level above instead of an empty list.
  $effect(() => {
    const { selectedSourceId, selectedAddressbookId, selectedGroup } = contactsView
    if (!selectedAddressbookId || !contactAddressbooks.loaded) return
    const book = contactAddressbooks.find(selectedAddressbookId)
    if (book && (!selectedGroup || book.groups.some(g => g.name === selectedGroup))) return
    selectSource(selectedSourceId, book?.id)
    void reloadContacts()
  })

  let showAdd = $state(false)

  // Settings dialog hoisted here so the sidebar's footer cog has a single
  // owner to flip — same pattern CalendarPane uses for its settings dialog.
  let showSettings = $state(false)

  // Edit-dialog state is hoisted to the pane so the 'e' keyboard shortcut and
  // ContactDetail's Edit button both route through one owner.
  let showEdit = $state(false)
  let editTarget = $state<v1.Contact | null>(null)

  function handleSourceSelected() {
    reloadContacts()
  }

  function openAdd() {
    showAdd = true
  }

  function openEdit(contact: v1.Contact | null) {
    if (!contact) return
    // Open for any writable source — local (always writable) or a CardDAV
    // source that has its writable flag enabled. Google/Microsoft sources
    // are gated to read-only until 2b.3 ships their write paths.
    const writable =
      contact.sourceId === 'aerion' || contactSourcesStore.isSourceWritable(contact.sourceId)
    if (!writable) return
    editTarget = contact
    showEdit = true
  }

  function composeToContact(contact: v1.Contact, email?: string) {
    const recipient = recipientOf(contact, email)
    if (recipient) onCompose({ to: [recipient] })
  }

  async function composeToGroup(addressbookId: string, group: string, field: GroupField) {
    try {
      const { recipients, skipped } = await groupRecipients(addressbookId, group)
      if (recipients.length === 0) {
        toasts.warning($_('contacts.toast.groupWithoutEmail'))
        return
      }
      if (skipped > 0) toasts.warning($_('contacts.toast.groupSkipped', { values: { count: skipped } }))
      onCompose({ [field]: recipients })
    } catch (err) {
      console.error('Failed to collect the recipients of a group:', err)
      toasts.error($_('contacts.toast.failedGroupCompose'))
    }
  }

  // 'm' writes to the open contact, or else to the selected group. The group
  // goes to Bcc, so a quick key press never exposes everyone's address.
  function composeToSelection() {
    const { detail, selectedAddressbookId, selectedGroup } = contactsView
    if (detail) {
      composeToContact(detail)
      return
    }
    if (selectedGroup) void composeToGroup(selectedAddressbookId, selectedGroup, 'bcc')
  }

  async function handleCreated(id: string, sourceId: string, addressbookId: string) {
    // After a successful Add, switch the sidebar to the source the contact
    // landed in so the user sees it in context. Local lands in 'local:manual';
    // CardDAV lands in its addressbook, which also works when that is hidden.
    const isLocal = sourceId === 'local' || sourceId.startsWith('local:')
    const target = isLocal ? 'local:manual' : sourceId
    await contactAddressbooks.load()
    selectSource(target, addressbookId)
    await reloadContacts()
    await activateContact(id)
  }

  // 'e' opens the edit dialog for the currently-selected contact. Wired via
  // the extension-shortcut registry: App.svelte's global key handler calls
  // dispatchExtensionShortcut, which only invokes this when the Contacts
  // extension is the active rail pane (so 'e' on the mail side stays free).
  const unregEdit = registerExtensionShortcut('contacts', KEY.CONTACT_EDIT, () => {
    openEdit(contactsView.detail)
  })
  const unregCompose = registerExtensionShortcut('contacts', KEY.CONTACT_COMPOSE, composeToSelection)
  // Ctrl/Cmd+N opens the new-contact dialog. AddContactDialog's own
  // autoFillFromSidebar reads contactsView.selectedSourceId, so the
  // pre-selected addressbook tracks whatever the sidebar has focused
  // — same path the "+" button takes today.
  const unregNew = registerExtensionShortcut('contacts', KEY.CONTACT_NEW, () => {
    showAdd = true
  })

  // Ctrl/Cmd+Shift+A: sync every configured contact source. Same chord
  // as mail's "sync all accounts" — extension dispatch routes only when
  // contacts is the active rail.
  const unregSyncAll = registerExtensionShortcut('contacts', KEY.CONTACT_SYNC_ALL, () => {
    void runSyncAll()
  })

  // Ctrl/Cmd+Shift+S: sync the focused source. selectedSourceId points
  // at a CardDAV/OAuth source UUID for real entries; '' / 'local' /
  // 'local:manual' / 'local:collected' are built-in slices with no
  // remote to sync — the handler skips those and toasts.
  const unregSyncFocused = registerExtensionShortcut('contacts', KEY.CONTACT_SYNC_FOCUSED, () => {
    void runSyncFocused()
  })

  async function runSyncAll() {
    try {
      await contactSourcesStore.syncAll()
      await reloadContacts()
      toasts.success($_('contacts.toast.syncAllSucceeded'))
    } catch (err) {
      const msg = (err as Error)?.message ?? String(err)
      toasts.error(msg)
    }
  }

  async function runSyncFocused() {
    const id = contactsView.selectedSourceId
    const isBuiltin = id === '' || id === 'local' || id.startsWith('local:')
    if (isBuiltin) {
      toasts.warning($_('contacts.toast.syncNoSource'))
      return
    }
    try {
      await contactSourcesStore.syncSource(id)
      await reloadContacts()
      toasts.success($_('contacts.toast.syncSucceeded'))
    } catch (err) {
      const msg = (err as Error)?.message ?? String(err)
      toasts.error(msg)
    }
  }

  onDestroy(unregEdit)
  onDestroy(unregCompose)
  onDestroy(unregNew)
  onDestroy(unregSyncAll)
  onDestroy(unregSyncFocused)
</script>

<PaneLayout>
  <ContactsSidebar
    onSelect={handleSourceSelected}
    onOpenSettings={() => { showSettings = true }}
    onComposeGroup={composeToGroup}
  />
  <ContactList onAdd={openAdd} />
  <ContactDetail onEdit={openEdit} onCompose={composeToContact} onComposeGroup={composeToGroup} />
</PaneLayout>

<AddContactDialog bind:open={showAdd} onCreated={handleCreated} />
<ContactEditDialog bind:open={showEdit} contact={editTarget} />
<ContactsSettingsDialog bind:open={showSettings} />
