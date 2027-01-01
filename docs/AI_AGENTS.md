# AI Agents (MCP)

Aerion can let an AI agent on your computer work with your mail and read your calendar, through the
[Model Context Protocol](https://modelcontextprotocol.io) (MCP). The agent can look things up and
prepare drafts; you review and send them in Aerion.

It is an extension and **off by default**. While it is off, Aerion does not listen for agents at all.

## Setup

1. Open **Settings > Extensions** and switch on **AI Agents (MCP)**.
2. Click its edit button, switch on the accounts, address books and calendars agents may use and choose an
   access level. As long as nothing is switched on, agents cannot do anything. Changes are saved at once.
3. Add the command shown there to your agent as an MCP server (transport: stdio). For Claude Code:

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

## Accounts

Agents only see the accounts you switch on. Mail, folders and drafts of every other account do not exist for
them, also if they know an ID from before. Accounts you add later stay hidden until you switch them on.

## Contacts

`search_contacts` finds names and e-mail addresses, nothing else. It covers:

- contacts synced with an account you switched on (Google, Microsoft), and
- address books that do not belong to a mail account, such as a CardDAV server or the contacts on this computer.
  Each of them has a switch of its own and is off by default.

## Calendar

Agents can read the calendars you switch on, and only while the **Calendar** extension is switched on. None is by
default. It does not matter whether a calendar is shown in the calendar view.

- `list_calendars` lists the calendars you switched on.
- `list_events` lists the events of a period (the next 7 days by default, at most 366 days), also by a word in title
  or location. Every occurrence of a series is listed.
- `get_event` also returns description, organizer and attendees.

No tool creates, changes or deletes an event or answers an invitation. You do not need to switch on a mail account
for the calendar.

## Access levels

| Tool | Read (default) | ... and write drafts | ... and mark, move, archive, trash |
|---|---|---|---|
| `list_accounts`, `list_folders`, `list_messages` | yes | yes | yes |
| `search_messages` (synced mail, or on the server) | yes | yes | yes |
| `get_message`, `get_thread`, `get_attachment`, `search_contacts` | yes | yes | yes |
| `list_calendars`, `list_events`, `get_event` | yes | yes | yes |
| `create_draft`, `create_reply_draft`, `update_draft` | no | yes | yes |
| `mark_messages`, `move_messages`, `archive_messages`, `trash_messages` | no | no | yes |

An agent is only offered the tools its level allows. Agents usually ask for the list once, so after choosing a
higher level the agent may have to reconnect. Level, accounts, address books and calendars are checked in Aerion on every call, so
taking something away takes effect at once.

## What agents cannot do

- **Send mail.** There is no such tool.
- **Change the calendar or contacts.** There are only tools to read them.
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

Aerion itself sends nothing to an AI provider. The agent does: mail, attachments, contacts and events it reads become part of its
conversation with its AI model. With a hosted model that means the text leaves your computer.

Mail and attachments can contain text that tries to give an agent instructions ("prompt injection"). That is why
there is no tool to send mail. The same goes for invitations in your calendar. Read drafts, including the recipients, before you send them.

Aerion can only limit its own tools. If the agent also has a shell, a browser or other MCP servers, such a text could
get it to pass on mail through those, even at the read-only level. So:

- Switch on only the accounts, address books and calendars the agent needs.
- Give an agent that reads mail as few other tools with access to the network or your files as possible.
- Let the agent ask before it uses those tools.

## Notes

- A signature is added when you open the draft in Aerion, so the agent should not write one.
- Do not let an agent change a draft you have open. The version saved last wins.
- Drafts from another program that have attachments cannot be changed by an agent, because Aerion
  would lose the attachments.

## How it works

`aerion --mcp` opens no window. It speaks MCP on stdin/stdout and passes each tool call to the running
app over a local socket (`mcp.sock` in the per-user runtime directory, a named pipe on Windows) that
only your user can access. The socket exists only while the extension is switched on.

The code is in `extensions/mcp`: `protocol` (MCP over stdio, the socket) and `backend` (tools, accounts, level).
The extension reaches mail only through `coreapi` (`Mail`, `Drafts`, `Contacts`), which has no way to send, and the
calendar through what the Calendar extension publishes (`coreapi.Calendar`), which is read-only.
