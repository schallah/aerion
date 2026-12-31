<script lang="ts">
  import { onMount } from 'svelte'
  import { _, locale } from 'svelte-i18n'
  import Icon from '@iconify/svelte'
  import SourceSidebar from '$lib/components/kit/SourceSidebar.svelte'
  import SourceItem from '$lib/components/kit/SourceItem.svelte'
  import SidebarFooter from '$lib/components/kit/SidebarFooter.svelte'
  import SidebarSyncStatus from '$lib/components/kit/SidebarSyncStatus.svelte'
  import AddressbookItem from './AddressbookItem.svelte'
  import ContactGroupItem from './ContactGroupItem.svelte'
  import { contactAddressbooks } from '$extensions/contacts/frontend/stores/contactAddressbooks.svelte'
  import { contactSourcesStore } from '$extensions/contacts/frontend/stores/contactSources.svelte'
  import { contactsView, reloadContacts, selectSource } from '$extensions/contacts/frontend/stores/contactsView.svelte'
  import { toasts } from '$lib/stores/toast'
  import type { GroupField } from '$extensions/contacts/frontend/stores/composeRecipients'
  // @ts-ignore - wailsjs bindings
  import type { backend } from '$wailsjs/go/models'

  interface Props {
    onSelect: () => void
    onOpenSettings?: () => void
    onComposeGroup: (addressbookId: string, group: string, field: GroupField) => void
  }

  const { onSelect, onOpenSettings, onComposeGroup }: Props = $props()

  onMount(() => {
    contactSourcesStore.load()
    contactAddressbooks.load()
  })

  // Source IDs:
  //   ''                  → all (merged search across every source)
  //   'local'             → all local contacts (manual + collected)
  //   'local:manual'      → user-added local contacts
  //   'local:collected'   → auto-collected from sent mail
  // Plus the user's configured sources, each with a UUID id. Below a CardDAV
  // source follow its addressbooks, each with its contact groups. `id` is the
  // row key; what a row opens is in sourceId / book / group.
  type SidebarItem = {
    id: string
    label: string
    icon: string
    sourceId: string
    book?: backend.AddressbookView
    group?: backend.ContactGroup
  }

  const bookKey = (bookId: string) => `book:${bookId}`
  const groupKey = (bookId: string, group: string) => `group:${bookId}:${group}`

  const selectedKey = $derived.by(() => {
    const { selectedSourceId, selectedAddressbookId, selectedGroup } = contactsView
    if (!selectedAddressbookId) return selectedSourceId
    if (!selectedGroup) return bookKey(selectedAddressbookId)
    return groupKey(selectedAddressbookId, selectedGroup)
  })

  function bookItems(book: backend.AddressbookView, collator: Intl.Collator): SidebarItem[] {
    const base = { sourceId: book.sourceId, icon: '', book }
    const row: SidebarItem = { ...base, id: bookKey(book.id), label: book.name }
    if (book.groupsCollapsed) return [row]
    const groups = [...book.groups].sort((a, b) => collator.compare(a.name, b.name))
    return [row, ...groups.map(group => ({ ...base, id: groupKey(book.id, group.name), label: group.name, group }))]
  }

  // Reactive — re-runs when locale changes because $_ is referenced inside.
  const sections = $derived.by(() => {
    const builtins: SidebarItem[] = [
      { id: '', sourceId: '', label: $_('contacts.sidebar.all'), icon: 'mdi:account-multiple' },
      { id: 'local', sourceId: 'local', label: $_('contacts.sidebar.localAll'), icon: 'mdi:folder-account-outline' },
      { id: 'local:manual', sourceId: 'local:manual', label: $_('contacts.sidebar.localManual'), icon: 'mdi:account-plus-outline' },
      { id: 'local:collected', sourceId: 'local:collected', label: $_('contacts.sidebar.localCollected'), icon: 'mdi:email-outline' },
    ]
    const collator = new Intl.Collator($locale ?? undefined, { numeric: true })
    const carddavItems: SidebarItem[] = contactSourcesStore.sources.flatMap(s => [
      { id: s.id, sourceId: s.id, label: s.name, icon: 'mdi:server' },
      ...contactAddressbooks.books
        .filter(b => b.sourceId === s.id)
        .flatMap(b => bookItems(b, collator)),
    ])
    return [
      { items: builtins },
      { heading: $_('contacts.sidebar.sourcesHeading'), items: carddavItems },
    ]
  })

  function pick(id: string) {
    const it = sections.flatMap(s => s.items).find(i => i.id === id)
    if (!it) return
    selectSource(it.sourceId, it.book?.id, it.group?.name)
    onSelect()
  }

  async function saveView(book: backend.AddressbookView, change: { hidden?: boolean; groupsCollapsed?: boolean }) {
    try {
      await contactAddressbooks.save(book.id, change)
    } catch (err) {
      console.error('Failed to save addressbook view:', err)
      toasts.error($_('contacts.toast.failedAddressbookView'))
    }
  }

  async function toggleHidden(book: backend.AddressbookView) {
    await saveView(book, { hidden: !book.hidden })
    // Only the combined lists depend on it; an opened addressbook does not.
    if (!contactsView.selectedAddressbookId) void reloadContacts()
  }

  function toggleGroups(book: backend.AddressbookView) {
    // The selected group's row is about to disappear: move up to its book.
    if (!book.groupsCollapsed && contactsView.selectedGroup && contactsView.selectedAddressbookId === book.id) {
      pick(bookKey(book.id))
    }
    void saveView(book, { groupsCollapsed: !book.groupsCollapsed })
  }
</script>

<SourceSidebar
  title={$_('contacts.sidebar.title')}
  {sections}
  selectedId={selectedKey}
  onSelect={pick}
>
  {#snippet item(it: SidebarItem, { active })}
    {#if it.book && it.group}
      {@const { book, group } = it}
      <ContactGroupItem
        name={it.label}
        count={group.count}
        {active}
        onclick={() => pick(it.id)}
        onCompose={(field) => onComposeGroup(book.id, group.name, field)}
      />
    {:else if it.book}
      {@const book = it.book}
      <AddressbookItem
        {book}
        {active}
        onclick={() => pick(it.id)}
        onToggleHidden={() => toggleHidden(book)}
        onToggleGroups={() => toggleGroups(book)}
      />
    {:else}
      <SourceItem icon={it.icon} label={it.label} {active} onclick={() => pick(it.id)} />
    {/if}
  {/snippet}

  {#snippet sectionEmpty(_section: { heading?: string; items: SidebarItem[] })}
    <p class="mx-4 my-1 text-xs text-muted-foreground">{$_('contacts.sidebar.noSources')}</p>
  {/snippet}

  {#snippet footerContent()}
    <SidebarFooter>
      {#snippet leading()}
        <SidebarSyncStatus
          syncing={contactSourcesStore.syncing}
          idleLabel={$_('contacts.sidebar.idle')}
          syncingLabel={$_('contacts.sidebar.syncing')}
          onSync={() => contactSourcesStore.syncAll()}
        />
      {/snippet}
      {#snippet trailing()}
        <button
          class="p-1 rounded hover:bg-muted/40"
          title={$_('contacts.sidebar.settings')}
          onclick={() => onOpenSettings?.()}
          type="button"
          aria-label={$_('contacts.sidebar.settings')}
        >
          <Icon icon="mdi:cog-outline" class="w-4 h-4" />
        </button>
      {/snippet}
    </SidebarFooter>
  {/snippet}
</SourceSidebar>
