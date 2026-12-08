# Sealed channels

A sealed channel is a channel where the Zulip server stores and routes
only ciphertext. Use it when the relay runs on a machine that you trust
with plaintext (for example a work laptop) but the Zulip server is a
server that must not see the text (for example your home server).

The wire format is the one of
[zlite-relay](https://github.com/kfet/zlite-relay): the crypto is the
library [zulip-seal](https://github.com/kfet/zulip-seal). A `zlite-edge`
in front of the server opens the channel for your clients and seals what
you send. The relay is one more writer on the channel, the same as a
`zlite-bridge`. The edge does not need a change.

## What the relay does in a sealed channel

- **Posts, edits and topic moves are sealed.** The content and the topic
  name go out as a `zb1.` envelope and a `t.` topic token. A move is
  `change_one` only, with the content sealed again for the new topic, and
  with no move notices.
- **Everything that comes in is opened.** Events, `/messages` reads and
  single-message reads. **Content that does not open is dropped**: the
  relay never answers, reads back or shows plaintext from a sealed
  channel, and it never sees text that it cannot authenticate.
- **Reactions are plain.** They carry no text.
- **These are refused**, because the server would see plaintext or the
  envelope cannot follow:
  - widgets (`!opts` buttons, polls): the panel is posted as text;
  - files (`send_file`, the outbox, the "answer.md" rescue upload);
  - a topic move of more than one message (`rename_topic`, a resolve, the
    topic status moves), and a move of a human's message;
  - a move into or out of a sealed channel (archive, routes);
  - a branch out of a sealed channel into another channel (`!branch`,
    the `branch` tool, :fork_and_knife:).
- **Lists keep sealed topics in their channel.** An owner's `!inbox`,
  a view and a notify entry in another channel do not show them.
- **Messages are shorter.** One message must fit in one envelope (7000
  bytes of JSON), so the relay splits its answers at about 1100 code
  points. A longer one-shot post (a command reply) goes out as several
  messages.
- **The topic token cache** (token → name) is saved sealed, by default in
  `<state_dir>/sealed/<channel id>.topics`.
- A message mirrored by a `zlite-bridge` names its author in the
  envelope; the relay shows that name as the sender.

## Declassify

The one way plaintext leaves a sealed channel. When an owner adds the
agreed reaction (default `:outbox_tray:`) to a message in a sealed
channel, the relay posts ONE plaintext copy of it, as
`**Name:** text`, to a configured unsealed channel and topic.

- Only the reaction of a user in `owner_ids` counts.
- Each message is copied once. The ids already copied are saved sealed in
  `<state_dir>/sealed/<channel id>.declassified`, so a reaction removed
  and added again, or a restart, makes no second copy.
- The relay logs each copy (message id, channel ids, user id), never the
  content.

## Strict mode (`seal.required`)

Strict mode makes sure that no config can open a plaintext path:

```json
{ "seal": { "required": true } }
```

- **Start.** The relay does not start unless every channel in `channels`
  is in `sealed_channels` and its key loads, `dms` is false, `channels`
  has no `"*"`, and every view and notify entry, route destination and
  named `archive_channel` is a sealed channel. A `declassify` block stops the relay too, unless
  `"allow_declassify": true` is set.
- **Run time.** The relay refuses, and logs without content (only ids),
  every call that would reach an unsealed target: a post, edit, topic
  move, topic delete, typing notice or reaction outside a sealed
  channel, every direct message (owner notices and update offers
  included), and every upload. The large-file upload paths are off.
- A key that does not load stops the relay, in strict mode and out of it.
- **`zulip-acp check-config` checks the same rules without the server**
  (and so does every start and reload): it lists every problem at once —
  each unsealed channel, view, notice, route or archive target, `dms`,
  `files.public_url`, a declassify without `allow_declassify` or into a
  sealed channel, and each missing, too-open or bad key file — and exits
  1. It prints field names and paths, never a key or content. Without
  the server a name and an id cannot be matched, so write each channel
  the same way in `channels` and in `sealed_channels`.

## Leak paths

What can put plaintext on the Zulip server, and what closes it:

| Path | Normal sealed channel | Strict mode |
|---|---|---|
| Posts, edits, topic names in the channel | sealed | sealed |
| Typing notice | topic token | topic token; refused elsewhere |
| Widgets, polls | not sent | not sent |
| Files (uploads) | refused for the channel | refused everywhere |
| Topic moves (rename, resolve, archive, routes) | refused | refused |
| Branch to another channel; `!inbox`, views, notices in another channel | sealed topics are left out | start check: all targets sealed |
| Direct messages (conversations, owner notices, update offers) | plaintext | refused |
| Other unsealed channels | plaintext | start check + refused |
| Reactions | plain emoji, no text | plain emoji; refused outside sealed channels |
| Declassify | on when configured | off unless `allow_declassify` |
| Content that does not open | dropped | dropped |

What the relay cannot close: the agent itself. An agent with a shell or
network tools can send what it reads anywhere. Give the agent of a
sealed relay only the tools you trust it with. The relay's own disk
(journal, session state, logs of ids) and the MCP Apps host (loopback
HTTP, when `mcp_apps.public_url` is set) hold plaintext on the trusted
host; neither reaches the Zulip server.

## Set up

1. **Key.** Use the key file of the edge: the edge holds one key file for
   all of its sealed streams. Make it with `zlite-bridge keygen -epoch 1
   -out stream.keys` and enrol it to the edge as the zlite-relay README
   tells (`zlite-edge identity`, `zlite-bridge wrap`, `zlite-edge
   unwrap`). Never send the key through the Zulip server. Put a copy on
   the relay host with mode 0600.
2. **Edge.** Add the channel to the `streams` list of the edge config
   (`{"id": <channel id>, "name": "<channel name>"}`) and restart the
   edge.
3. **Relay.** Serve the channel and seal it:

   ```json
   {
     "channels": ["work"],
     "sealed_channels": [
       {
         "channel": "12",
         "key_file": "/path/to/stream.keys",
         "declassify": {
           "channel": "notes",
           "topic": "declassified",
           "owner_ids": [8]
         }
       }
     ]
   }
   ```

   Give the channel by id: a sealed channel that the relay cannot find
   stops the relay at start, so that it can never serve the channel in
   plaintext.

On Linux the relay holds the keys in `memfd_secret` memory. On a platform
without it (macOS) the keys are in ordinary memory, and the relay logs a
warning.

## Rotation

Add an epoch to the key file (`zlite-bridge keygen -epoch N+1`), enrol it
to the edge again, and copy it to the relay. Reload the relay. New
messages use the newest epoch; old epochs stay to read history. Topic
tokens change with the epoch, so a topic continues under a new token.
