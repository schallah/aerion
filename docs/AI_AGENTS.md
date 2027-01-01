# AI Agents (MCP)

Aerion can let an AI agent on your computer work with your mail, through the
[Model Context Protocol](https://modelcontextprotocol.io) (MCP). The agent can look things up and
prepare drafts; you review and send them in Aerion.

It is **off by default**. While it is off, Aerion does not listen for agents at all.

## Setup

1. Open **Settings > General > AI agents**, choose an access level and save.
2. Add the command shown there to your agent as an MCP server (transport: stdio). For Claude Code:

   ```bash
   # Flatpak
   claude mcp add aerion -- flatpak run io.github.hkdb.Aerion --mcp

   # Other installations
   claude mcp add aerion -- /path/to/aerion --mcp
   ```

Aerion has to be running. "Run in background" is enough, the window can be closed.

### "cannot reach Aerion" although it is running

On Linux, the agent has to pass the environment variable `XDG_RUNTIME_DIR` on to `aerion --mcp`. Without it,
the command looks for the running app in a different directory. The Claude desktop app does not seem to pass
it on. Set it in the agent's MCP configuration, where `1000` is your user ID (`id -u`):

```json
"aerion": {
  "command": "flatpak",
  "args": ["run", "io.github.hkdb.Aerion", "--mcp"],
  "env": { "XDG_RUNTIME_DIR": "/run/user/1000" }
}
```

## Access levels

| Tool | Read mail and write drafts | Also mark, move, archive and trash |
|---|---|---|
| `list_accounts`, `list_folders`, `list_messages` | yes | yes |
| `search_messages` (synced mail, or on the server) | yes | yes |
| `get_message`, `get_thread`, `get_attachment`, `search_contacts` | yes | yes |
| `create_draft`, `create_reply_draft`, `update_draft` | yes | yes |
| `mark_messages`, `move_messages`, `archive_messages`, `trash_messages` | no | yes |

The level is checked in Aerion on every call, so lowering it takes effect at once.

## What agents cannot do

- **Send mail.** There is no such tool.
- **Delete mail permanently.** `trash_messages` moves to the trash.
- **Read encrypted mail**, its attachments, or change encrypted drafts. Decrypted text stays on your screen.
- **Get programs or scripts** that are attached to a message (`.exe`, `.js`, `.sh` and the like).

## Attachments

`get_attachment` hands over text files (also CSV) as text and pictures as images. Everything else, such
as PDF and Office documents, is passed on as a file. Whether the agent can read it is up to the agent:
Claude Code saves the file in its own session folder and opens it from there. That copy stays there
until Claude Code cleans up.

- Attachments are downloaded from the mail server, so Aerion has to be online.
- The limit is 20 MB per file. Some agents accept less.
- If several attachments of a message have the same name, only the first one can be read.

## Privacy

Aerion itself sends nothing to an AI provider. The agent does: mail and attachments it reads become part of its
conversation with its AI model. With a hosted model that means the text leaves your computer.

Mail and attachments can contain text that tries to give an agent instructions ("prompt injection"). That is why
there is no tool to send mail. Read drafts, including the recipients, before you send them.

## Notes

- A signature is added when you open the draft in Aerion, so the agent should not write one.
- Do not let an agent change a draft you have open. The version saved last wins.
- Drafts from another program that have attachments cannot be changed by an agent, because Aerion
  would lose the attachments.

## How it works

`aerion --mcp` opens no window. It speaks MCP on stdin/stdout and passes each tool call to the running
app over a local socket (`mcp.sock` in the per-user runtime directory, a named pipe on Windows) that
only your user can access. The code is in `internal/mcp` (protocol, tool definitions, socket) and
`app/agent*.go` (access check, tools).
