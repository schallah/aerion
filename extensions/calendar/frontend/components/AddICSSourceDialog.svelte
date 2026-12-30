<script lang="ts">
  // AddICSSourceDialog — subscribes to a published .ics feed (read-only).
  //
  // The backend downloads and checks the feed before it creates anything, so
  // an error shown here means nothing was added. Color is optional; empty
  // falls back to the HSL hash via colorOfHex.

  import { _ } from 'svelte-i18n'
  import * as Dialog from '$lib/components/ui/dialog'
  import { Button } from '$lib/components/ui/button'
  import { Input } from '$lib/components/ui/input'
  import { Label } from '$lib/components/ui/label'
  import ColorPicker from '$lib/components/kit/ColorPicker.svelte'
  import Icon from '@iconify/svelte'
  import { toasts } from '$lib/stores/toast'
  import { dialogGuardOpen, dialogGuardClose } from '$lib/stores/dialogGuard'
  import { calendarSources } from '$extensions/calendar/frontend/stores/calendarSources.svelte'

  interface Props {
    open: boolean
  }

  let { open = $bindable(false) }: Props = $props()

  let name = $state('')
  let url = $state('')
  let color = $state('')
  let submitting = $state(false)
  let errorMessage = $state('')

  const isPlainHttp = $derived(url.trim().toLowerCase().startsWith('http://'))

  $effect(() => {
    if (!open) return
    dialogGuardOpen()
    return () => dialogGuardClose()
  })

  $effect(() => {
    if (!open) return
    name = ''
    url = ''
    color = ''
    errorMessage = ''
    submitting = false
  })

  async function handleSubmit() {
    if (submitting) return
    if (!name.trim()) {
      errorMessage = $_('calendar.icsSubscription.errorNameRequired')
      return
    }
    if (!url.trim()) {
      errorMessage = $_('calendar.icsSubscription.errorUrlRequired')
      return
    }
    submitting = true
    errorMessage = ''
    try {
      await calendarSources.addICSSource(name.trim(), url.trim(), color)
      toasts.success($_('calendar.icsSubscription.toastCreated', { values: { name: name.trim() } }))
      open = false
    } catch (err) {
      errorMessage = (err as Error)?.message ?? String(err)
    } finally {
      submitting = false
    }
  }

  // The inputs turn read-only instead of disabled while a request runs, so
  // keyboard focus survives a failed attempt.
  function handleKeydown(e: KeyboardEvent) {
    if (e.key !== 'Enter' || e.isComposing) return
    e.preventDefault()
    void handleSubmit()
  }

  // Keep the dialog up while a request runs: its outcome would be lost.
  function handleOpenChange(next: boolean) {
    if (next) return
    open = submitting
  }
</script>

<Dialog.Root bind:open={() => open, handleOpenChange}>
  <Dialog.Content class="max-w-md">
    <Dialog.Header>
      <Dialog.Title>{$_('calendar.icsSubscription.title')}</Dialog.Title>
      <Dialog.Description>{$_('calendar.icsSubscription.description')}</Dialog.Description>
    </Dialog.Header>

    <div class="space-y-3 mt-2">
      <div>
        <Label for="cal-ics-name">{$_('calendar.icsSubscription.nameLabel')}</Label>
        <Input
          id="cal-ics-name"
          type="text"
          placeholder={$_('calendar.icsSubscription.namePlaceholder')}
          bind:value={name}
          readonly={submitting}
          onkeydown={handleKeydown}
        />
      </div>

      <div>
        <Label for="cal-ics-url">{$_('calendar.icsSubscription.urlLabel')}</Label>
        <Input
          id="cal-ics-url"
          type="text"
          inputmode="url"
          autocomplete="off"
          spellcheck={false}
          placeholder="https://example.com/calendar.ics"
          bind:value={url}
          readonly={submitting}
          onkeydown={handleKeydown}
        />
        <p class="text-xs text-muted-foreground mt-1">{$_('calendar.icsSubscription.urlHelp')}</p>
        {#if isPlainHttp}
          <p class="text-xs text-amber-500 mt-1" role="status">{$_('calendar.icsSubscription.plainHttpWarning')}</p>
        {/if}
      </div>

      <div class="flex items-center gap-3">
        <Label>{$_('calendar.icsSubscription.colorLabel')}</Label>
        <ColorPicker value={color} onchange={(hex) => { color = hex }} />
        <span class="text-xs text-muted-foreground">
          {color || $_('calendar.icsSubscription.colorAuto')}
        </span>
      </div>

      {#if errorMessage}
        <div class="flex items-start gap-2 p-2 bg-destructive/10 rounded text-sm" role="alert">
          <Icon icon="mdi:alert-circle" class="w-4 h-4 text-destructive shrink-0 mt-0.5" />
          <div class="text-xs text-destructive break-words min-w-0">{errorMessage}</div>
        </div>
      {/if}
    </div>

    <div class="flex items-center justify-end gap-2 pt-4 border-t border-border mt-4">
      <Button variant="ghost" onclick={() => { open = false }} disabled={submitting}>
        {$_('calendar.common.cancel')}
      </Button>
      <Button onclick={handleSubmit} disabled={submitting}>
        {#if submitting}<Icon icon="mdi:loading" class="w-4 h-4 mr-1 animate-spin" />{/if}
        {$_('calendar.icsSubscription.submit')}
      </Button>
    </div>
  </Dialog.Content>
</Dialog.Root>
