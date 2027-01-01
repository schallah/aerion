<script lang="ts">
  // ImportICSDialog — copies the events of an .ics file into an existing local
  // or CalDAV calendar. The backend reads the file as soon as it is picked, so
  // the user sees what is in it before anything is stored.

  import { _, locale } from 'svelte-i18n'
  import { tick } from 'svelte'
  import * as Dialog from '$lib/components/ui/dialog'
  import * as Select from '$lib/components/ui/select'
  import { Button } from '$lib/components/ui/button'
  import { Label } from '$lib/components/ui/label'
  import Icon from '@iconify/svelte'
  import { toasts } from '$lib/stores/toast'
  import { dialogGuardOpen, dialogGuardClose } from '$lib/stores/dialogGuard'
  import { calendarSources } from '$extensions/calendar/frontend/stores/calendarSources.svelte'
  import { calendarSettings } from '$extensions/calendar/frontend/stores/calendarSettings.svelte'
  // @ts-ignore - wailsjs bindings
  import { Calendar_ImportICS, Calendar_PreviewICSImport } from '$wailsjs/go/app/App.js'
  // @ts-ignore - wailsjs bindings
  import { EventsOn } from '$wailsjs/runtime/runtime.js'
  // @ts-ignore - wailsjs bindings
  import type { backend } from '$wailsjs/go/models'

  interface Props {
    open: boolean
  }

  let { open = $bindable(false) }: Props = $props()

  let fileInput = $state<HTMLInputElement | null>(null)
  let fileName = $state('')
  let content = $state('')
  let preview = $state<backend.ICSImportPreview | null>(null)
  let calendarId = $state('')
  let importing = $state(false)
  let progress = $state({ done: 0, total: 0 })
  let errorMessage = $state('')

  // Google and Outlook are missing on purpose, see ImportICS in the backend.
  const targets = $derived.by(() => {
    const out: { id: string; name: string }[] = []
    for (const src of calendarSources.sources) {
      if (src.type !== 'local' && src.type !== 'caldav') continue
      for (const cal of calendarSources.calendarsBySource[src.id] || []) {
        if (!calendarSources.isWritable(cal.id)) continue
        const name = cal.displayName === src.name ? cal.displayName : `${cal.displayName} (${src.name})`
        out.push({ id: cal.id, name })
      }
    }
    return out
  })

  const dateFmt = $derived(new Intl.DateTimeFormat($locale || undefined, {
    dateStyle: 'medium',
    timeZone: calendarSettings.effectiveTimezone,
  }))

  const canImport = $derived(!importing && !!preview && preview.events > 0 && calendarId !== '')

  $effect(() => {
    if (!open) return
    dialogGuardOpen()
    return () => dialogGuardClose()
  })

  $effect(() => {
    if (!open) return
    fileName = ''
    content = ''
    preview = null
    calendarId = ''
    importing = false
    errorMessage = ''
  })

  // Preselect the default calendar, if it can take an import.
  $effect(() => {
    if (!open || calendarId !== '') return
    const preferred = targets.find((c) => c.id === calendarSettings.globalDefaultCalendarId)
    calendarId = (preferred ?? targets[0])?.id ?? ''
  })

  $effect(() => {
    if (!importing) return
    return EventsOn('calendar:import-progress', (d: { done: number; total: number }) => { progress = d })
  })

  async function handleFile(e: Event) {
    const input = e.currentTarget as HTMLInputElement
    const file = input.files?.[0]
    // Picking the same file again must fire another change event.
    input.value = ''
    if (!file) return
    fileName = file.name
    preview = null
    errorMessage = ''
    try {
      content = await file.text()
      preview = await Calendar_PreviewICSImport(content)
    } catch (err) {
      console.error('Failed to read calendar file:', err)
      errorMessage = $_('calendar.icsImport.errorFile')
    }
  }

  async function handleImport() {
    if (!canImport) return
    importing = true
    progress = { done: 0, total: 0 }
    errorMessage = ''
    try {
      // Let the effect above subscribe before the first progress event.
      await tick()
      const res = await Calendar_ImportICS(calendarId, content)
      const failed = res.total - res.imported - res.existing
      if (failed > 0) {
        errorMessage = $_('calendar.icsImport.errorPartial', {
          values: { imported: res.imported, failed, error: res.error ?? '' },
        })
        return
      }
      toasts.success(
        res.existing > 0
          ? $_('calendar.icsImport.toastDoneExisting', { values: { imported: res.imported, existing: res.existing } })
          : $_('calendar.icsImport.toastDone', { values: { imported: res.imported } }),
      )
      open = false
    } catch (err) {
      errorMessage = (err as Error)?.message ?? String(err)
    } finally {
      importing = false
    }
  }

  // Keep the dialog up during the import: its outcome would be lost.
  function handleOpenChange(next: boolean) {
    if (next) return
    open = importing
  }
</script>

<Dialog.Root bind:open={() => open, handleOpenChange}>
  <Dialog.Content class="max-w-md">
    <Dialog.Header>
      <Dialog.Title>{$_('calendar.icsImport.title')}</Dialog.Title>
      <Dialog.Description>{$_('calendar.icsImport.description')}</Dialog.Description>
    </Dialog.Header>

    <div class="space-y-3 mt-2">
      <div>
        <Label>{$_('calendar.icsImport.fileLabel')}</Label>
        <div class="flex items-center gap-2 mt-1 min-w-0">
          <Button variant="outline" onclick={() => fileInput?.click()} disabled={importing}>
            <Icon icon="mdi:folder-open-outline" class="w-4 h-4 mr-1" />
            {$_('calendar.icsImport.chooseFile')}
          </Button>
          <span class="text-sm truncate min-w-0" title={fileName}>{fileName}</span>
        </div>
        <input
          bind:this={fileInput}
          type="file"
          accept=".ics,text/calendar"
          class="hidden"
          onchange={handleFile}
        />
      </div>

      {#if preview}
        <div class="p-2 bg-muted/40 rounded text-sm space-y-0.5" role="status">
          <div>{$_('calendar.icsImport.summaryEvents', { values: { count: preview.events } })}</div>
          {#if preview.events > 0}
            <div class="text-xs text-muted-foreground">
              {dateFmt.formatRange(preview.firstUnix * 1000, preview.lastUnix * 1000)}
            </div>
            <div class="text-xs text-muted-foreground">
              {$_('calendar.icsImport.summaryReminders', { values: { count: preview.reminders } })}
            </div>
          {/if}
          {#if preview.unreadable > 0}
            <div class="text-xs text-amber-500">
              {$_('calendar.icsImport.summaryUnreadable', { values: { count: preview.unreadable } })}
            </div>
          {/if}
        </div>
      {/if}

      <div>
        <Label>{$_('calendar.icsImport.calendarLabel')}</Label>
        {#if targets.length === 0}
          <p class="text-xs text-destructive mt-1">{$_('calendar.icsImport.noCalendars')}</p>
        {/if}
        {#if targets.length > 0}
          <Select.Root value={calendarId} disabled={importing} onValueChange={(v) => { if (v) calendarId = v }}>
            <Select.Trigger class="h-9">
              {targets.find((c) => c.id === calendarId)?.name ?? ''}
            </Select.Trigger>
            <Select.Content>
              {#each targets as c (c.id)}
                <Select.Item value={c.id} label={c.name} />
              {/each}
            </Select.Content>
          </Select.Root>
        {/if}
      </div>

      {#if errorMessage}
        <div class="flex items-start gap-2 p-2 bg-destructive/10 rounded text-sm" role="alert">
          <Icon icon="mdi:alert-circle" class="w-4 h-4 text-destructive shrink-0 mt-0.5" />
          <div class="text-xs text-destructive break-words min-w-0">{errorMessage}</div>
        </div>
      {/if}
    </div>

    <div class="flex items-center justify-end gap-2 pt-4 border-t border-border mt-4">
      {#if importing && progress.total > 0}
        <span class="text-xs text-muted-foreground mr-auto" role="status">
          {$_('calendar.icsImport.progress', { values: { done: progress.done, total: progress.total } })}
        </span>
      {/if}
      <Button variant="ghost" onclick={() => { open = false }} disabled={importing}>
        {$_('calendar.common.cancel')}
      </Button>
      <Button onclick={handleImport} disabled={!canImport}>
        {#if importing}<Icon icon="mdi:loading" class="w-4 h-4 mr-1 animate-spin" />{/if}
        {$_('calendar.icsImport.submit')}
      </Button>
    </div>
  </Dialog.Content>
</Dialog.Root>
