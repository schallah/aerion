<script lang="ts">
  import Icon from '@iconify/svelte'
  import { _ } from '$lib/i18n'
  import type { folder } from '../../../../../wailsjs/go/models'

  interface Props {
    folders: folder.Folder[]
    /** Every folder is synced, so the sync checkboxes are fixed. */
    syncAll: boolean
    onSubscriptionToggle: (f: folder.Folder, subscribed: boolean) => void
    onNotifyToggle: (f: folder.Folder, enabled: boolean) => void
  }

  let { folders, syncAll, onSubscriptionToggle, onNotifyToggle }: Props = $props()

  const coreFolderTypes = ['inbox', 'drafts', 'sent']
</script>

<div class="space-y-2">
  <div class="space-y-1 max-h-48 overflow-y-auto">
    {#each folders as f (f.id)}
      {@const isCore = coreFolderTypes.includes(f.type)}
      {@const isSynced = syncAll || isCore || f.subscribed}
      <!-- pr-5 keeps the bell clear of the overlay scrollbar -->
      <div class="flex min-h-7 items-center gap-2 pr-5">
        <label class="flex flex-1 min-w-0 items-center gap-2 {isCore || syncAll ? 'opacity-60' : 'cursor-pointer'}">
          <input
            type="checkbox"
            checked={isSynced}
            disabled={isCore || syncAll}
            onchange={(e) => onSubscriptionToggle(f, (e.target as HTMLInputElement).checked)}
            class="rounded border-border"
          />
          <span class="text-sm truncate">{f.path}</span>
          {#if isCore}
            <span class="text-xs text-muted-foreground">({$_('account.alwaysSynced')})</span>
          {/if}
        </label>
        <!-- Inbox always notifies; Drafts and Sent only hold own messages -->
        {#if !isCore}
          <button
            type="button"
            class="shrink-0 rounded p-1 transition-colors hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-30 {f.notifyNewMail ? 'text-primary' : 'text-muted-foreground'}"
            aria-pressed={f.notifyNewMail}
            aria-label={$_('account.folderNotify', { values: { folder: f.path } })}
            title={$_('account.folderNotify', { values: { folder: f.path } })}
            disabled={!isSynced}
            onclick={() => onNotifyToggle(f, !f.notifyNewMail)}
          >
            <Icon icon={f.notifyNewMail ? 'mdi:bell' : 'mdi:bell-outline'} class="w-4 h-4" />
          </button>
        {/if}
      </div>
    {/each}
  </div>
  <p class="text-xs text-muted-foreground">
    {$_('account.folderNotifyHelp')}
  </p>
</div>
