<script lang="ts">
  // Address of an .ics subscription in the settings. The source row only holds
  // the host, because the full address may contain a secret key, so it is read
  // from the credential store when the settings show it.

  // @ts-ignore - wailsjs bindings
  import { Calendar_GetICSSourceURL } from '$wailsjs/go/app/App'
  // @ts-ignore - wailsjs bindings
  import type { backend } from '$wailsjs/go/models'
  import { logger } from '$extensions/calendar/frontend/lib/logger'

  interface Props {
    source: backend.Source
  }

  let { source }: Props = $props()

  let fullUrl = $state('')

  $effect(() => {
    void load(source.id)
  })

  async function load(id: string) {
    try {
      fullUrl = await Calendar_GetICSSourceURL(id)
    } catch (err) {
      logger.warn(`SubscriptionUrl: read address failed: ${err}`)
    }
  }
</script>

<div class="text-xs text-muted-foreground break-all select-text">{fullUrl || source.url}</div>
