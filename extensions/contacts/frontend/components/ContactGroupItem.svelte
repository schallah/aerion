<script lang="ts">
  // ContactGroupItem — sidebar row of one contact group (vCard category) below
  // its addressbook. Not focusable, for the same reason as kit SourceItem.

  import { _ } from 'svelte-i18n'
  import * as ContextMenu from '$lib/components/ui/context-menu'
  import type { GroupField } from '$extensions/contacts/frontend/stores/composeRecipients'

  interface Props {
    name: string
    count: number
    active?: boolean
    onclick: () => void
    onCompose: (field: GroupField) => void
  }

  const { name, count, active = false, onclick, onCompose }: Props = $props()
</script>

<ContextMenu.Root>
  <ContextMenu.Trigger>
    {#snippet child({ props })}
      <!-- svelte-ignore a11y_click_events_have_key_events -->
      <!-- svelte-ignore a11y_interactive_supports_focus -->
      <div
        {...props}
        role="option"
        aria-selected={active}
        class="flex items-center gap-2 mx-2 pl-14 pr-3 py-1 text-sm rounded-md text-left transition-colors cursor-pointer select-none {active
          ? 'bg-primary/10 text-primary font-medium'
          : 'text-foreground hover:bg-muted/50'}"
        {onclick}
      >
        <span class="truncate">{name}</span>
        <span class="ml-auto shrink-0 text-xs text-muted-foreground">{count}</span>
      </div>
    {/snippet}
  </ContextMenu.Trigger>
  <ContextMenu.Content>
    <ContextMenu.Item onSelect={() => onCompose('bcc')}>{$_('contacts.group.composeBcc')}</ContextMenu.Item>
    <ContextMenu.Item onSelect={() => onCompose('to')}>{$_('contacts.group.composeTo')}</ContextMenu.Item>
  </ContextMenu.Content>
</ContextMenu.Root>
