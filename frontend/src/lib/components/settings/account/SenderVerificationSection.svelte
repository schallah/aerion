<script lang="ts">
  import { onMount } from 'svelte'
  import { Input } from '$lib/components/ui/input'
  import { addToast } from '$lib/stores/toast'
  import { _ } from '$lib/i18n'
  // @ts-ignore - wailsjs path
  import { GetTrustedAuthServer, SetTrustedAuthServer } from '../../../../../wailsjs/go/app/App'

  interface Props {
    accountId: string
  }

  let { accountId }: Props = $props()

  let server = $state('')
  let savedServer = ''

  onMount(async () => {
    try {
      savedServer = await GetTrustedAuthServer(accountId)
      server = savedServer
    } catch (err) {
      console.error('Failed to load trusted authentication server:', err)
    }
  })

  async function save() {
    const value = server.trim().toLowerCase()
    if (value === savedServer) return
    try {
      await SetTrustedAuthServer(accountId, value)
      savedServer = value
      server = value
      addToast({ type: 'success', message: $_('security.trustedAuthServerSaved') })
    } catch (err) {
      console.error('Failed to update trusted authentication server:', err)
      addToast({ type: 'error', message: $_('security.failedToUpdateTrustedAuthServer') })
    }
  }
</script>

<div class="space-y-2">
  <label for="trusted-auth-server" class="text-sm font-medium">{$_('security.trustedAuthServer')}</label>
  <Input
    id="trusted-auth-server"
    bind:value={server}
    placeholder={$_('security.trustedAuthServerAuto')}
    spellcheck={false}
    autocomplete="off"
    onchange={save}
  />
  <p class="text-xs text-muted-foreground">{$_('security.trustedAuthServerHelp')}</p>
</div>
