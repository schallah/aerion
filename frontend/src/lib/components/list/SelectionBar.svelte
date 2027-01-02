<script lang="ts">
  import Icon from '@iconify/svelte'
  import { fly } from 'svelte/transition'
  import * as DropdownMenu from '$lib/components/ui/dropdown-menu'
  import { _ } from '$lib/i18n'

  interface Props {
    count: number           // Checked conversations
    folderType: string
    isStarred: boolean      // Every checked conversation is starred
    isRead: boolean         // Every checked conversation is read
    onClear: () => void
    onSelectAll: () => void
    onArchive: () => void
    onDelete: () => void
    onMove: () => void
    onCopy: () => void
    onSpam: () => void
    onToggleStar: () => void
    onToggleRead: () => void
  }

  let {
    count,
    folderType,
    isStarred,
    isRead,
    onClear,
    onSelectAll,
    onArchive,
    onDelete,
    onMove,
    onCopy,
    onSpam,
    onToggleStar,
    onToggleRead,
  }: Props = $props()

  // Below this width the labels no longer fit, the icons keep their tooltips
  const LABEL_MIN_WIDTH = 380
  let width = $state(0)
  const showLabels = $derived(width >= LABEL_MIN_WIDTH)

  const isTrashFolder = $derived(folderType === 'trash')
  const isSpamFolder = $derived(folderType === 'spam')
  const deleteLabel = $derived($_(isTrashFolder ? 'contextMenu.deletePermanently' : 'contextMenu.delete'))
</script>

{#snippet action(icon: string, label: string, title: string, onclick: () => void, danger: boolean = false)}
  <button
    type="button"
    class="flex flex-shrink-0 flex-col items-center gap-0.5 rounded-md px-1.5 py-1 transition-colors {danger
      ? 'text-destructive hover:bg-destructive/10'
      : 'text-foreground hover:bg-muted'}"
    {title}
    aria-label={title}
    {onclick}
  >
    <Icon {icon} class="h-5 w-5" />
    {#if showLabels}
      <span class="max-w-20 truncate text-[11px] leading-tight">{label}</span>
    {/if}
  </button>
{/snippet}

<!-- Floats over the list instead of pushing it: a list that moves when the first
     box is checked would put the next click on the wrong row. -->
<div
  class="absolute inset-x-2 bottom-2 z-20 flex items-center gap-1 rounded-lg border border-border bg-popover px-1.5 py-1 text-popover-foreground shadow-lg"
  role="toolbar"
  aria-label={$_('messageList.selectedCount', { values: { count } })}
  bind:clientWidth={width}
  transition:fly={{ y: 16, duration: 150 }}
>
  <button
    type="button"
    class="flex-shrink-0 rounded-md p-1.5 text-muted-foreground transition-colors hover:bg-muted"
    title={$_('messageList.clearSelection')}
    aria-label={$_('messageList.clearSelection')}
    onclick={onClear}
  >
    <Icon icon="mdi:close" class="h-5 w-5" />
  </button>
  <!-- Gives way first when space is tight, the number stays readable -->
  <span class="mr-auto min-w-0 truncate text-sm font-medium" aria-live="polite">
    {showLabels ? $_('messageList.selectedCount', { values: { count } }) : count}
  </span>

  {@render action('mdi:archive-outline', $_('contextMenu.archive'), $_('contextMenu.archive'), onArchive)}
  {@render action(isTrashFolder ? 'mdi:delete-forever' : 'mdi:delete-outline', $_('contextMenu.delete'), deleteLabel, onDelete, true)}
  {@render action('mdi:folder-move-outline', $_('messageList.move'), $_('contextMenu.moveTo'), onMove)}

  <DropdownMenu.Root>
    <DropdownMenu.Trigger
      class="flex-shrink-0 rounded-md p-1.5 text-foreground transition-colors hover:bg-muted"
      title={$_('messageList.moreActions')}
      aria-label={$_('messageList.moreActions')}
    >
      <Icon icon="mdi:dots-vertical" class="h-5 w-5" />
    </DropdownMenu.Trigger>
    <DropdownMenu.Content side="top" align="end">
      <DropdownMenu.Item onSelect={onToggleRead}>
        <Icon icon={isRead ? 'mdi:email-outline' : 'mdi:email-open-outline'} class="mr-2 h-4 w-4" />
        {$_(isRead ? 'contextMenu.markAsUnread' : 'contextMenu.markAsRead')}
      </DropdownMenu.Item>
      <DropdownMenu.Item onSelect={onToggleStar}>
        <Icon icon={isStarred ? 'mdi:star' : 'mdi:star-outline'} class="mr-2 h-4 w-4 {isStarred ? 'text-yellow-500' : ''}" />
        {$_(isStarred ? 'contextMenu.removeStar' : 'contextMenu.star')}
      </DropdownMenu.Item>
      <DropdownMenu.Item onSelect={onSpam}>
        <Icon icon={isSpamFolder ? 'mdi:email-check-outline' : 'mdi:alert-octagon-outline'} class="mr-2 h-4 w-4" />
        {$_(isSpamFolder ? 'contextMenu.markAsNotSpam' : 'contextMenu.markAsSpam')}
      </DropdownMenu.Item>
      <DropdownMenu.Item onSelect={onCopy}>
        <Icon icon="mdi:content-copy" class="mr-2 h-4 w-4" />
        {$_('contextMenu.copyTo')}
      </DropdownMenu.Item>
      <DropdownMenu.Separator />
      <DropdownMenu.Item onSelect={onSelectAll}>
        <Icon icon="mdi:checkbox-multiple-marked-outline" class="mr-2 h-4 w-4" />
        {$_('viewer.selectAll')}
      </DropdownMenu.Item>
    </DropdownMenu.Content>
  </DropdownMenu.Root>
</div>
