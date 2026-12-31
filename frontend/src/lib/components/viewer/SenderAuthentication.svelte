<script lang="ts">
  import Icon from '@iconify/svelte'
  import { _ } from '$lib/i18n'
  // @ts-ignore - wailsjs path
  import { authresults } from '../../../../wailsjs/go/models'
  // @ts-ignore - wailsjs path
  import { GetSenderAuthentication } from '../../../../wailsjs/go/app/App'

  interface Props {
    messageId: string
  }

  let { messageId }: Props = $props()

  // null: nothing to show (still loading, or sent mail)
  let verdict = $state<authresults.Verdict | null>(null)
  let isOpen = $state(false)

  const detailsId = $derived(`sender-auth-${messageId}`)

  $effect(() => {
    const id = messageId
    verdict = null
    isOpen = false
    GetSenderAuthentication(id)
      .then(result => {
        if (id === messageId) verdict = result
      })
      .catch(err => console.error('Failed to get sender authentication:', id, err))
  })

  const appearance = $derived.by(() => {
    switch (verdict?.status) {
      case 'pass':
        return { icon: 'mdi:check-decagram-outline', label: $_('viewer.authPass'), note: $_('viewer.authPassNote') }
      case 'fail':
        return {
          icon: 'mdi:alert-outline',
          label: $_('viewer.authFail', { values: { domain: verdict.domain || $_('viewer.unknown').toLowerCase() } }),
          note: $_('viewer.authFailNote'),
        }
      case 'none':
        return { icon: 'mdi:minus-circle-outline', label: $_('viewer.authNone'), note: $_('viewer.authNoneNote') }
      default:
        return { icon: 'mdi:help-circle-outline', label: $_('viewer.authUnchecked'), note: $_('viewer.authUncheckedNote') }
    }
  })

  const isWarning = $derived(verdict?.status === 'fail')
</script>

{#if verdict}
  <div
    class="mb-4 text-xs {isWarning
      ? 'px-3 py-2 bg-amber-50 dark:bg-amber-950/30 border border-amber-200 dark:border-amber-800 rounded-md text-amber-700 dark:text-amber-300'
      : 'text-muted-foreground'}"
  >
    <button
      type="button"
      class="flex items-center gap-1.5 text-left rounded hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-primary {isWarning ? 'text-sm' : ''}"
      aria-expanded={isOpen}
      aria-controls={detailsId}
      onclick={() => isOpen = !isOpen}
      onkeydown={(e) => { if (e.key === 'Enter' || e.key === ' ') e.stopPropagation() }}
    >
      <Icon icon={appearance.icon} class="w-4 h-4 flex-shrink-0" />
      <span>{appearance.label}</span>
      <Icon icon={isOpen ? 'mdi:chevron-up' : 'mdi:chevron-down'} class="w-3.5 h-3.5 flex-shrink-0" />
    </button>

    {#if isOpen}
      <div id={detailsId} class="mt-2 ml-6 space-y-1.5">
        <p>{appearance.note}</p>
        {#if verdict.checks.length > 0}
          <ul class="space-y-0.5">
            {#each verdict.checks as check, i (i)}
              <li class="flex gap-2">
                <span class="w-12 font-medium">{check.method.toUpperCase()}</span>
                <span class="w-16">{check.result}</span>
                <span class="break-all">{check.domain || ''}</span>
              </li>
            {/each}
          </ul>
        {/if}
        {#if verdict.server}
          <p>{$_('viewer.authCheckedBy', { values: { server: verdict.server } })}</p>
        {/if}
        {#if verdict.otherServers.length > 0}
          <p class="break-words">{$_('viewer.authOtherServers', { values: { servers: verdict.otherServers.join(', ') } })}</p>
        {/if}
      </div>
    {/if}
  </div>
{/if}
