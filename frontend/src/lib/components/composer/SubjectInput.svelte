<script lang="ts">
  // Single-line subject field backed by a ProseMirror editor, for the same
  // reason as PlainTextEditor: the shared Spellcheck extension can underline
  // misspellings there, which a native <input> can't do. The document is exactly
  // one paragraph; a long subject wraps visually but never contains a newline.
  import { onMount } from 'svelte'
  import { Editor, Node } from '@tiptap/core'
  import StarterKit from '@tiptap/starter-kit'
  import Placeholder from '@tiptap/extension-placeholder'
  import { Spellcheck } from '$lib/spellcheck/plugin'

  interface Props {
    value?: string
    id: string
    label: string
    onkeydown?: (e: KeyboardEvent) => void
  }
  let { value = $bindable(''), id, label, onkeydown }: Props = $props()

  let element = $state<HTMLDivElement | null>(null)
  let editor: Editor | null = null

  function toSingleLine(text: string): string {
    return text.replace(/\s*[\r\n]+\s*/g, ' ')
  }

  function setFromValue(v: string) {
    const text = toSingleLine(v)
    if (!editor || editor.getText() === text) return
    // Kept out of the history: undo must not empty a prefilled subject.
    editor
      .chain()
      .setMeta('addToHistory', false)
      .setContent({ type: 'doc', content: [{ type: 'paragraph', content: text ? [{ type: 'text', text }] : [] }] }, false)
      .run()
  }

  onMount(() => {
    // The body editor starts the spellcheck worker with the user's settings;
    // the extension picks it up as soon as the dictionaries are ready.
    editor = new Editor({
      element: element!,
      extensions: [
        Node.create({ name: 'doc', topNode: true, content: 'paragraph' }),
        // Keep paragraph, text and history only.
        StarterKit.configure({
          document: false,
          bold: false,
          italic: false,
          strike: false,
          code: false,
          heading: false,
          bulletList: false,
          orderedList: false,
          listItem: false,
          blockquote: false,
          codeBlock: false,
          horizontalRule: false,
          hardBreak: false,
        }),
        Placeholder.configure({ placeholder: label }),
        Spellcheck,
      ],
      editorProps: {
        attributes: {
          id,
          class: 'text-sm focus:outline-none break-words',
          role: 'textbox',
          'aria-label': label,
          'aria-multiline': 'false',
          spellcheck: 'false',
        },
        handleKeyDown: (_view, e) => e.key === 'Enter',
        // Pasted and dropped text goes in as plain text on one line.
        handlePaste: (view, e) => {
          const text = toSingleLine(e.clipboardData?.getData('text/plain') ?? '').trim()
          if (text) view.dispatch(view.state.tr.insertText(text).scrollIntoView())
          return true
        },
        handleDOMEvents: {
          // Leave dropped files to the composer, which attaches them. Returning
          // true only keeps ProseMirror from inserting their paths as text.
          drop: (_view, e) => !!e.dataTransfer && (e.dataTransfer.files.length > 0 || e.dataTransfer.types.includes('text/uri-list')),
        },
        handleDrop: (view, e, _slice, moved) => {
          if (moved) return false
          const at = view.posAtCoords({ left: e.clientX, top: e.clientY })
          const text = toSingleLine(e.dataTransfer?.getData('text/plain') ?? '').trim()
          if (at && text) view.dispatch(view.state.tr.insertText(text, at.pos))
          return true
        },
      },
      content: '',
      onUpdate: ({ editor }) => {
        value = editor.getText()
      },
    })
    setFromValue(value)
    return () => {
      editor?.destroy()
      editor = null
    }
  })

  // External writes to `value` (reply/forward seed, draft restore) flow into the
  // editor. The comparison skips the echo from our own onUpdate.
  $effect(() => setFromValue(value))
</script>

<!-- svelte-ignore a11y_no_static_element_interactions (the editor inside is the textbox) -->
<div bind:this={element} class="subject-input flex-1 min-w-0" {onkeydown}></div>

<style>
  /* Same placeholder color as the recipient inputs above */
  .subject-input :global(.ProseMirror p.is-editor-empty:first-child::before) {
    color: #9ca3af;
  }
</style>
