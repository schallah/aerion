<script lang="ts">
  import Icon from '@iconify/svelte'
  import { _ } from '$lib/i18n'

  interface Props {
    /** Number of conversations with a star */
    count: number
    selected: boolean
    onSelect: () => void
  }

  let { count, selected, onSelect }: Props = $props()
</script>

<!-- Starred mail of all folders and accounts -->
<div class="px-2 py-1">
  <button
    class="w-full flex items-center gap-2 px-2 py-1.5 rounded-md transition-colors {selected
      ? 'bg-primary/10 text-primary'
      : 'hover:bg-muted/50'}"
    data-sidebar-item="starred"
    onclick={onSelect}
  >
    <Icon icon="mdi:star" class="w-4 h-4 flex-shrink-0 text-yellow-500" />
    <span class="flex-1 text-left text-sm font-medium truncate">{$_('messageList.filterStarred')}</span>
    {#if count > 0}
      <!-- A total, so quieter than an unread badge -->
      <span class="px-1.5 py-0.5 text-xs font-medium rounded-full border border-border text-muted-foreground">
        {count}
      </span>
    {/if}
  </button>
</div>
