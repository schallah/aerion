<script lang="ts">
  // McpSettingsDialog — what AI agents may do, with which accounts, address books
  // and calendars, and the command that connects them. Every change is saved at once.
  //
  // Opens via Settings → Extensions → Edit button on the MCP row.

  import { _ } from 'svelte-i18n'
  import Icon from '@iconify/svelte'
  import * as Dialog from '$lib/components/ui/dialog'
  import * as Select from '$lib/components/ui/select'
  import { Button } from '$lib/components/ui/button'
  import { Label } from '$lib/components/ui/label'
  import Switch from '$lib/components/ui/switch/Switch.svelte'
  import { toasts } from '$lib/stores/toast'
  // @ts-ignore - wailsjs bindings
  import { Mcp_GetSettings, Mcp_SetAccounts, Mcp_SetAddressBooks, Mcp_SetCalendars, Mcp_SetLevel } from '$wailsjs/go/app/App'
  // @ts-ignore - wailsjs bindings
  import type { backend } from '$wailsjs/go/models'

  interface Choice {
    id: string
    allowed: boolean
  }

  interface Props {
    open: boolean
    onClose?: () => void
  }

  let { open = $bindable(false), onClose }: Props = $props()

  let settings = $state<backend.McpSettings | null>(null)
  let saving = $state(false)
  let copied = $state(false)

  const levels = $derived([
    { value: 'read', label: $_('mcp.settings.levelRead') },
    { value: 'drafts', label: $_('mcp.settings.levelDrafts') },
    { value: 'organize', label: $_('mcp.settings.levelOrganize') },
  ])
  const nothingAllowed = $derived(
    settings !== null && ![...settings.accounts, ...settings.addressBooks, ...settings.calendars].some((item) => item.allowed)
  )

  $effect(() => {
    if (open) void load()
  })

  async function load() {
    copied = false
    try {
      settings = await Mcp_GetSettings()
    } catch (err) {
      console.error('Failed to load MCP settings:', err)
      settings = null
      toasts.error($_('mcp.settings.loadFailed'))
    }
  }

  // Shows what is really stored afterwards, also when saving failed.
  async function save(change: () => Promise<void>) {
    saving = true
    try {
      await change()
    } catch (err) {
      console.error('Failed to save MCP settings:', err)
      toasts.error($_('mcp.settings.saveFailed'))
    }
    await load()
    saving = false
  }

  function toggle(items: Choice[], id: string, allowed: boolean, store: (ids: string[]) => Promise<void>) {
    const ids = items.filter((item) => (item.id === id ? allowed : item.allowed)).map((item) => item.id)
    void save(() => store(ids))
  }

  async function copyCommand() {
    try {
      await navigator.clipboard.writeText(settings?.command ?? '')
      copied = true
    } catch (err) {
      console.error('Failed to copy the command:', err)
      toasts.error($_('toast.failedToCopy'))
    }
  }

  function handleClose() {
    open = false
    onClose?.()
  }
</script>

{#snippet choice(items: Choice[], id: string, name: string, detail: string, allowed: boolean, store: (ids: string[]) => Promise<void>)}
  <div class="flex items-center justify-between gap-3 rounded-md border border-border p-3">
    <Label for={`mcp-choice-${id}`} class="min-w-0">
      <span class="block truncate">{name}</span>
      {#if detail}
        <span class="block truncate text-xs font-normal text-muted-foreground">{detail}</span>
      {/if}
    </Label>
    <Switch
      id={`mcp-choice-${id}`}
      checked={allowed}
      disabled={saving}
      onCheckedChange={(v) => toggle(items, id, v, store)}
    />
  </div>
{/snippet}

<Dialog.Root bind:open onOpenChange={(v) => { if (!v) handleClose() }}>
  <Dialog.Content class="max-w-2xl">
    <Dialog.Header>
      <Dialog.Title>{$_('mcp.settings.title')}</Dialog.Title>
      <Dialog.Description>{$_('mcp.settings.description')}</Dialog.Description>
    </Dialog.Header>

    {#if settings}
      <div class="space-y-6 mt-2 max-h-[60vh] overflow-y-auto pr-1">
        {#if nothingAllowed}
          <p class="flex items-center gap-2 text-xs text-foreground">
            <Icon icon="mdi:information-outline" class="w-4 h-4 flex-shrink-0" />
            {$_('mcp.settings.nothingAllowed')}
          </p>
        {/if}

        <section class="space-y-2">
          <h3 class="text-sm font-semibold text-foreground">{$_('mcp.settings.accounts')}</h3>
          <p class="text-xs text-muted-foreground">{$_('mcp.settings.accountsHelp')}</p>
          {#each settings.accounts as account (account.id)}
            {@render choice(settings.accounts, account.id, account.name, account.email, account.allowed, Mcp_SetAccounts)}
          {/each}
        </section>

        <section class="space-y-2">
          <h3 class="text-sm font-semibold text-foreground">{$_('mcp.settings.addressBooks')}</h3>
          <p class="text-xs text-muted-foreground">{$_('mcp.settings.addressBooksHelp')}</p>
          {#each settings.addressBooks as book (book.id)}
            {@render choice(settings.addressBooks, book.id, book.id === 'local' ? $_('mcp.settings.localContacts') : book.name, '', book.allowed, Mcp_SetAddressBooks)}
          {/each}
        </section>

        <section class="space-y-2">
          <h3 class="text-sm font-semibold text-foreground">{$_('mcp.settings.calendars')}</h3>
          <p class="text-xs text-muted-foreground">
            {settings.calendarOn ? $_('mcp.settings.calendarsHelp') : $_('mcp.settings.calendarOff')}
          </p>
          {#each settings.calendars as calendar (calendar.id)}
            {@render choice(settings.calendars, calendar.id, calendar.name, calendar.source, calendar.allowed, Mcp_SetCalendars)}
          {/each}
        </section>

        <section class="space-y-2">
          <h3 class="text-sm font-semibold text-foreground">{$_('mcp.settings.level')}</h3>
          <Select.Root value={settings.level} disabled={saving} onValueChange={(value) => void save(() => Mcp_SetLevel(value))}>
            <Select.Trigger>
              <Select.Value>
                {levels.find((level) => level.value === settings?.level)?.label ?? settings.level}
              </Select.Value>
            </Select.Trigger>
            <Select.Content>
              {#each levels as level (level.value)}
                <Select.Item value={level.value} label={level.label} />
              {/each}
            </Select.Content>
          </Select.Root>
          <p class="text-xs text-muted-foreground">{$_('mcp.settings.levelHelp')}</p>
        </section>

        <section class="space-y-2">
          <h3 class="text-sm font-semibold text-foreground">{$_('mcp.settings.command')}</h3>
          <div class="flex items-start gap-2">
            <code class="flex-1 select-text break-all rounded bg-muted px-2 py-1.5 text-xs">{settings.command}</code>
            <Button variant="outline" size="sm" onclick={copyCommand} title={$_('viewer.copy')} aria-label={$_('viewer.copy')}>
              <Icon icon={copied ? 'mdi:check' : 'mdi:content-copy'} class="w-4 h-4" />
            </Button>
          </div>
          <p class="text-xs text-muted-foreground">{$_('mcp.settings.commandHelp')}</p>
        </section>
      </div>
    {/if}

    <div class="flex items-center justify-end gap-2 pt-4 border-t border-border mt-4">
      <Button variant="ghost" onclick={handleClose}>{$_('common.close')}</Button>
    </div>
  </Dialog.Content>
</Dialog.Root>
