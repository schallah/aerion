<script lang="ts">
  // ContactGroupItem — sidebar row of one contact group (vCard category) below
  // its addressbook. Not focusable, for the same reason as kit SourceItem.

  interface Props {
    name: string
    count: number
    active?: boolean
    onclick: () => void
  }

  const { name, count, active = false, onclick }: Props = $props()
</script>

<!-- svelte-ignore a11y_click_events_have_key_events -->
<!-- svelte-ignore a11y_interactive_supports_focus -->
<div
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
