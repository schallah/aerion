<script lang="ts">
  import { onMount } from 'svelte'
  import Icon from '@iconify/svelte'
  import * as Select from '$lib/components/ui/select'
  import { Label } from '$lib/components/ui/label'
  import { _ } from '$lib/i18n'
  // @ts-ignore - wailsjs path
  import { GetAgentCommand } from '../../../../wailsjs/go/app/App.js'

  interface Props {
    /** "off", "drafts" or "organize" */
    agentAccess: string
  }

  let { agentAccess = $bindable() }: Props = $props()

  let command = $state('')

  const options = $derived([
    { value: 'off', label: $_('settingsGeneral.agentAccessOff') },
    { value: 'drafts', label: $_('settingsGeneral.agentAccessDrafts') },
    { value: 'organize', label: $_('settingsGeneral.agentAccessOrganize') },
  ])

  onMount(async () => {
    try {
      command = await GetAgentCommand()
    } catch (err) {
      console.error('Failed to load the agent command:', err)
    }
  })
</script>

<div class="space-y-4">
  <h3 class="text-sm font-medium flex items-center gap-2">
    <Icon icon="mdi:robot-outline" class="w-4 h-4" />
    {$_('settingsGeneral.agents')}
  </h3>

  <div class="space-y-2">
    <Label>{$_('settingsGeneral.agentAccess')}</Label>
    <Select.Root value={agentAccess} onValueChange={(value) => agentAccess = value}>
      <Select.Trigger>
        <Select.Value>
          {options.find(opt => opt.value === agentAccess)?.label || agentAccess}
        </Select.Value>
      </Select.Trigger>
      <Select.Content>
        {#each options as opt (opt.value)}
          <Select.Item value={opt.value} label={opt.label} />
        {/each}
      </Select.Content>
    </Select.Root>
    <p class="text-xs text-muted-foreground">
      {$_('settingsGeneral.agentAccessHelp')}
    </p>
  </div>

  {#if agentAccess !== 'off' && command}
    <div class="space-y-2">
      <Label>{$_('settingsGeneral.agentCommand')}</Label>
      <code class="block select-text break-all rounded bg-muted px-2 py-1.5 text-xs">{command}</code>
      <p class="text-xs text-muted-foreground">
        {$_('settingsGeneral.agentCommandHelp')}
      </p>
    </div>
  {/if}
</div>
