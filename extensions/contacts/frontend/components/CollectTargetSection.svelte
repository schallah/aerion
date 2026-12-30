<script lang="ts">
  // Settings section: where Aerion saves people the user writes to for the
  // first time. Offers the addressbooks of writable CardDAV sources.

  import { onMount } from 'svelte'
  import { _ } from 'svelte-i18n'
  import * as Select from '$lib/components/ui/select'
  import { Label } from '$lib/components/ui/label'
  import { contactAddressbooks } from '$extensions/contacts/frontend/stores/contactAddressbooks.svelte'
  import { contactCollect } from '$extensions/contacts/frontend/stores/contactCollect.svelte'
  import { contactSourcesStore } from '$extensions/contacts/frontend/stores/contactSources.svelte'
  import { toasts } from '$lib/stores/toast'

  // Select items need a non-empty value.
  const LOCAL = 'local'

  let saving = $state(false)

  const target = $derived(contactCollect.target)
  const options = $derived([
    { value: LOCAL, label: $_('contacts.settings.collectLocal') },
    ...contactAddressbooks.books.flatMap((book) => {
      const source = contactSourcesStore.sources.find((s) => s.id === book.sourceId)
      return source?.writable ? [{ value: book.id, label: `${source.name} – ${book.name}` }] : []
    }),
  ])
  const selected = $derived(target.addressbookId || LOCAL)
  const selectedLabel = $derived(
    options.find((o) => o.value === selected)?.label ?? $_('contacts.settings.collectUnavailable'),
  )

  onMount(() => {
    void contactAddressbooks.load()
    void contactCollect.load()
  })

  async function choose(value: string) {
    if (value === selected) return
    saving = true
    try {
      await contactCollect.save(value === LOCAL ? '' : value)
    } catch (err) {
      console.error('Failed to save the target for new recipients:', err)
      toasts.error($_('contacts.toast.failedCollectTarget'))
    } finally {
      saving = false
    }
  }
</script>

<section>
  <h3 class="text-sm font-semibold text-foreground mb-2">{$_('contacts.settings.collectHeading')}</h3>
  <p class="text-xs text-muted-foreground mb-3">{$_('contacts.settings.collectDescription')}</p>

  <Label>{$_('contacts.settings.collectLabel')}</Label>
  <Select.Root value={selected} onValueChange={choose} disabled={saving}>
    <Select.Trigger>
      <Select.Value>{selectedLabel}</Select.Value>
    </Select.Trigger>
    <Select.Content>
      {#each options as opt (opt.value)}
        <Select.Item value={opt.value} label={opt.label} />
      {/each}
    </Select.Content>
  </Select.Root>

  {#if options.length === 1}
    <p class="text-xs text-muted-foreground mt-2">{$_('contacts.settings.collectNeedsWriteAccess')}</p>
  {/if}
  {#if target.pending > 0}
    <p class="text-xs text-muted-foreground mt-2">
      {$_('contacts.settings.collectPending', { values: { count: target.pending } })}
    </p>
  {/if}
  {#if target.lastError}
    <p class="text-xs text-destructive mt-2 break-words">
      {$_('contacts.settings.collectError', { values: { error: target.lastError } })}
    </p>
  {/if}
</section>
