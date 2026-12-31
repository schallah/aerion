<script lang="ts">
  // Comma-separated categories with suggestions from all contacts. Any other
  // text is still accepted, so new categories need no extra step.

  import { onMount } from 'svelte'
  import { _ } from 'svelte-i18n'
  import Icon from '@iconify/svelte'
  import { Input } from '$lib/components/ui/input'
  import { Label } from '$lib/components/ui/label'
  // @ts-ignore - wailsjs bindings
  import { Contacts_ListCategories as ListCategories } from '$wailsjs/go/app/App'

  interface Props {
    value: string
    disabled?: boolean
  }

  let { value = $bindable(''), disabled = false }: Props = $props()

  const LIST_ID = 'cf-categories-list'

  let known = $state<string[]>([])
  let open = $state(false)
  let typing = $state(false)
  let caret = $state(0)
  let highlighted = $state(-1)
  let input: HTMLInputElement | null = null

  onMount(async () => {
    try {
      known = ((await ListCategories()) || []).sort((a: string, b: string) => a.localeCompare(b))
    } catch (err) {
      console.error('Failed to load categories:', err)
    }
  })

  // The entry the caret is in, and the entries around it.
  const entry = $derived.by(() => {
    const start = value.lastIndexOf(',', caret - 1) + 1
    const next = value.indexOf(',', caret)
    const end = next < 0 ? value.length : next
    return { start, end, text: value.slice(start, end).trim() }
  })
  // While typing, the list completes the entry. Otherwise it offers further
  // categories if there is nothing to complete.
  const adding = $derived(!typing && (known.includes(entry.text) || !known.some(completesEntry)))

  function completesEntry(category: string): boolean {
    return category.toLowerCase().includes(entry.text.toLowerCase())
  }

  const suggestions = $derived.by(() => {
    const others = adding ? value : value.slice(0, entry.start) + value.slice(entry.end)
    const used = new Set(others.split(',').map((c) => c.trim().toLowerCase()))
    const query = adding ? '' : entry.text.toLowerCase()
    const matches = known.filter(
      (c) => c !== entry.text && !used.has(c.toLowerCase()) && c.toLowerCase().includes(query),
    )
    const startsWithQuery = (c: string) => c.toLowerCase().startsWith(query)
    return [...matches.filter(startsWithQuery), ...matches.filter((c) => !startsWithQuery(c))]
  })
  const listShown = $derived(open && suggestions.length > 0)

  function show(e: Event, isTyping: boolean) {
    input = e.currentTarget as HTMLInputElement
    caret = input.selectionStart ?? value.length
    typing = isTyping
    open = true
    // Enter completes what is being typed, but never picks something unasked.
    highlighted = isTyping && entry.text !== '' ? 0 : -1
  }

  function pick(category: string) {
    const before = (adding ? value : value.slice(0, entry.start)).trim().replace(/,$/, '')
    const after = adding ? '' : value.slice(entry.end).replace(/^[,\s]+/, '')
    const head = `${before ? `${before}, ` : ''}${category}, `
    value = head + after
    open = false
    // The caret can only move once the new text is in the field.
    requestAnimationFrame(() => {
      input?.focus()
      input?.setSelectionRange(head.length, head.length)
      open = false
    })
  }

  function move(step: number) {
    highlighted = Math.min(Math.max(highlighted + step, 0), suggestions.length - 1)
    document.getElementById(`${LIST_ID}-${highlighted}`)?.scrollIntoView({ block: 'nearest' })
  }

  // Capture phase: the dialog listens for Escape on the document and would
  // close together with the list.
  function handleKeyDown(e: KeyboardEvent) {
    if (e.key === 'ArrowDown' && !listShown) {
      e.preventDefault()
      show(e, false)
      return
    }
    if (!listShown) return
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        move(1)
        return
      case 'ArrowUp':
        e.preventDefault()
        move(-1)
        return
      case 'Enter':
        if (highlighted < 0) return
        e.preventDefault()
        pick(suggestions[highlighted])
        return
      case 'Escape':
        e.preventDefault()
        e.stopPropagation()
        open = false
        return
    }
  }
</script>

<div>
  <Label for="cf-categories">{$_('contacts.edit.categoriesLabel')}</Label>
  <div class="relative">
    <Input
      id="cf-categories"
      type="text"
      class="pr-9"
      bind:value
      placeholder={$_('contacts.edit.categoriesPlaceholder')}
      {disabled}
      autocomplete="off"
      role="combobox"
      aria-autocomplete="list"
      aria-expanded={listShown}
      aria-controls={LIST_ID}
      aria-activedescendant={listShown && highlighted >= 0 ? `${LIST_ID}-${highlighted}` : undefined}
      onfocus={(e) => show(e, false)}
      onclick={(e) => show(e, false)}
      oninput={(e) => show(e, true)}
      onblur={() => (open = false)}
      onkeydowncapture={handleKeyDown}
    />
    <Icon
      icon="mdi:chevron-down"
      class="pointer-events-none absolute right-3 top-3 h-4 w-4 opacity-50"
    />
    {#if listShown}
      <div
        id={LIST_ID}
        role="listbox"
        aria-label={$_('contacts.edit.categoriesLabel')}
        class="absolute z-10 mt-1 max-h-48 w-full overflow-y-auto rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg"
      >
        {#each suggestions as category, i (category)}
          <!-- mousedown, not click: the field would lose focus and close the list first. -->
          <button
            type="button"
            id={`${LIST_ID}-${i}`}
            role="option"
            aria-selected={i === highlighted}
            tabindex="-1"
            class="block w-full truncate rounded-sm px-2 py-1.5 text-left text-sm hover:bg-accent {i === highlighted ? 'bg-accent' : ''}"
            onmousedown={(e) => {
              e.preventDefault()
              pick(category)
            }}
          >
            {category}
          </button>
        {/each}
      </div>
    {/if}
  </div>
</div>
