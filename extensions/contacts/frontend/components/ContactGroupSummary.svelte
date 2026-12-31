<script lang="ts">
  // ContactGroupSummary — what the detail pane shows while a contact group is
  // selected but no contact is open: its size and "write email" to everyone.

  import { _ } from 'svelte-i18n'
  import Icon from '@iconify/svelte'
  import { Button } from '$lib/components/ui/button'
  import type { GroupField } from '$extensions/contacts/frontend/stores/composeRecipients'

  interface Props {
    name: string
    count: number
    onCompose: (field: GroupField) => void
  }

  const { name, count, onCompose }: Props = $props()
</script>

<Icon icon="mdi:account-multiple-outline" width="48" height="48" />
<div class="max-w-full text-center">
  <h1 class="m-0 text-xl font-semibold text-foreground break-words">{name}</h1>
  <p class="m-0 mt-1 text-sm">{$_('contacts.group.count', { values: { count } })}</p>
</div>
<div class="flex flex-wrap justify-center gap-2">
  <Button size="sm" onclick={() => onCompose('bcc')}>
    <Icon icon="mdi:email-multiple" class="w-4 h-4 mr-1" />
    {$_('contacts.group.composeBcc')}
  </Button>
  <Button variant="outline" size="sm" onclick={() => onCompose('to')}>
    {$_('contacts.group.composeTo')}
  </Button>
</div>
<p class="m-0 text-xs text-center">{$_('contacts.group.bccNote')}</p>
<p class="m-0 text-sm text-center">{$_('contacts.detail.emptyState')}</p>
