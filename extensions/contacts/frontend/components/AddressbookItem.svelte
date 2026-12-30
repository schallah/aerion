<script lang="ts">
  // AddressbookItem — sidebar row of one CardDAV addressbook: arrow for its
  // groups, checkbox for "show in the combined lists", name to open it.
  //
  // Like kit SourceItem the row itself is not focusable; the sidebar moves the
  // selection. Arrow and checkbox are reached with Tab. They keep Enter and
  // Space to themselves, because the sidebar treats Enter as "open selected".

  import { _ } from 'svelte-i18n'
  import Icon from '@iconify/svelte'
  // @ts-ignore - wailsjs bindings
  import type { backend } from '$wailsjs/go/models'

  interface Props {
    book: backend.AddressbookView
    active?: boolean
    onclick: () => void
    onToggleHidden: () => void
    onToggleGroups: () => void
  }

  const { book, active = false, onclick, onToggleHidden, onToggleGroups }: Props = $props()

  const groupsLabel = $derived(
    book.groupsCollapsed
      ? $_('contacts.sidebar.expandGroups', { values: { name: book.name } })
      : $_('contacts.sidebar.collapseGroups', { values: { name: book.name } }),
  )

  function keepActivationKeys(e: KeyboardEvent) {
    if (e.key === 'Enter' || e.key === ' ') e.stopPropagation()
  }
</script>

<!-- svelte-ignore a11y_click_events_have_key_events -->
<!-- svelte-ignore a11y_interactive_supports_focus -->
<div
  role="option"
  aria-selected={active}
  class="flex items-center gap-1.5 mx-2 pl-3 pr-3 py-1.5 text-sm rounded-md text-left transition-colors cursor-pointer select-none {active
    ? 'bg-primary/10 text-primary font-medium'
    : 'text-foreground hover:bg-muted/50'}"
  {onclick}
>
  {#if book.groups.length > 0}
    <button
      type="button"
      class="shrink-0 rounded hover:bg-muted"
      aria-expanded={!book.groupsCollapsed}
      aria-label={groupsLabel}
      onclick={(e) => { e.stopPropagation(); onToggleGroups() }}
      onkeydown={keepActivationKeys}
    >
      <Icon icon={book.groupsCollapsed ? 'mdi:chevron-right' : 'mdi:chevron-down'} class="w-4 h-4" />
    </button>
  {:else}
    <span class="w-4 shrink-0" aria-hidden="true"></span>
  {/if}
  <input
    type="checkbox"
    class="shrink-0 cursor-pointer accent-primary"
    checked={!book.hidden}
    aria-label={$_('contacts.sidebar.showAddressbook', { values: { name: book.name } })}
    title={$_('contacts.sidebar.showAddressbook', { values: { name: book.name } })}
    onclick={(e) => { e.stopPropagation(); onToggleHidden() }}
    onkeydown={keepActivationKeys}
  />
  <span class="truncate {book.hidden && !active ? 'text-muted-foreground' : ''}">{book.name}</span>
</div>
