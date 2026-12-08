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
- A key kept in plaintext at rest (`key_file`, or `key_age` with a
  native identity) stops the relay, as does a key that cannot be held in
  locked memory or a process whose core dumps cannot be turned off.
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
   unwrap`). Never send the key through the Zulip server.
2. **Protect the key on the relay host** (next section), then delete the
   plaintext copy.
3. **Edge.** Add the channel to the `streams` list of the edge config
   (`{"id": <channel id>, "name": "<channel name>"}`) and restart the
   edge.
4. **Relay.** Serve the channel and seal it, for example on a Mac:

   ```json
   {
     "seal": { "required": true },
     "channels": ["12"],
     "sealed_channels": [
       {
         "channel": "12",
         "key_age": {
           "file": "/path/to/stream.keys.age",
           "identity": "/path/to/se.identity",
           "plugin_dir": "/opt/homebrew/bin"
         }
       }
     ]
   }
   ```

   Give the channel by id: a sealed channel that the relay cannot find
   stops the relay at start, so that it can never serve the channel in
   plaintext. Run `zulip-acp check-config` before every reload.

## Key at rest

Set exactly one of these per sealed channel:

| Key | Where it rests | Platform |
|---|---|---|
| `key_age` | the key file, encrypted with age to a hardware plugin identity. The plugin unwraps it at start | macOS: **Secure Enclave** (age-plugin-se). Linux: TPM (age-plugin-tpm) |
| `key_credential` | a systemd credential, encrypted by `systemd-creds` with the **TPM**, decrypted by systemd for the unit | Linux |
| `key_file` + `insecure_key_file: true` | the key file in plaintext (mode 0600) | any; testing only |

`seal.required` and `check-config` refuse a plaintext key: `key_file`,
and a `key_age` whose identity is a native age key (the identity on disk
opens the key file).

**macOS (Secure Enclave).** The relay uses no cgo: an unsigned binary
cannot keep its own key in the Secure Enclave or in a device-only
Keychain item (both need a signed entitlement). age-plugin-se can: its
P-256 key is made in the Secure Enclave, is bound to this Mac
(ThisDeviceOnly) and cannot be exported. The identity file holds only a
handle that no other device can use.

```sh
brew install age age-plugin-se
age-plugin-se keygen --access-control=none -o ~/.config/zulip-acp/se.identity
chmod 600 ~/.config/zulip-acp/se.identity
age -r "$(age-plugin-se recipients -i ~/.config/zulip-acp/se.identity)" \
    -o ~/.config/zulip-acp/stream.keys.age stream.keys
rm -P stream.keys        # keep the original only where you enrolled the edge
```

`--access-control=none` is needed because the relay starts with no user
present: a key that asks for Touch ID or a password cannot be unwrapped
by a launchd agent. `plugin_dir` must be absolute: the relay looks for
`age-plugin-se` there and nowhere else (launchd has a short `PATH`), and
refuses a plugin, or a plugin directory, that group or others can
write. age-plugin-se needs `HOME`: a launchd agent gets it from its
user, but if the plist sets `EnvironmentVariables`, keep `HOME` in it.

**Linux (TPM, systemd).** Encrypt the key file to the TPM and give it to
the unit:

```sh
systemd-creds encrypt --with-key=tpm2 --name=zulip-acp-stream stream.keys \
    /etc/credstore.encrypted/zulip-acp-stream     # system unit
# a user unit needs systemd 256 or later: systemd-creds --user encrypt ...
shred -u stream.keys
```

```ini
[Service]
LoadCredentialEncrypted=zulip-acp-stream:/etc/credstore.encrypted/zulip-acp-stream
```

and set `"key_credential": "zulip-acp-stream"`. `check-config` run
outside the unit cannot see the credential and does not check it; the
start does. Or use `key_age` with age-plugin-tpm.

**Key in memory.** On Linux the keys are in `memfd_secret` pages (not in
the kernel direct map, not readable through `/proc/<pid>/mem`); on macOS
in `mlock`ed pages. The relay turns off core dumps, and on macOS denies
debugger attach (`PT_DENY_ATTACH`). A Linux relay stays dumpable, so
that `zulip-acp status` can still find it. With `seal.required`, the
relay does not start when it cannot lock the memory or turn off core
dumps.

## Rotation

Add an epoch to the key file (`zlite-bridge keygen -epoch N+1`), enrol it
to the edge again, and protect it on the relay host again (`key_age` or
`key_credential`). Reload the relay. New
messages use the newest epoch; old epochs stay to read history. Topic
tokens change with the epoch, so a topic continues under a new token.
