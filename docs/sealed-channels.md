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
`zlite-bridge`. All parties must use zulip-seal v0.3 or later: v0.3
replaced the shared key with a post-quantum design, and it does not read
the older `zb1.` messages. See the
[zulip-seal README](https://github.com/kfet/zulip-seal#readme) for the
full design and wire forms.

## What the relay does in a sealed channel

- **Posts, edits and topic moves are sealed.** The content and the topic
  name go out as a `zb2.` envelope and a `t.` topic token. The new topic
  token is of the current epoch, and the topic token cache learns it.
- **Only the relay's own messages move.** The envelope binds the topic
  token (it is in the authenticated data), and only the sender can seal a
  body again. A message that the server moves without a new seal does not
  open any more. So the relay moves each of its messages with
  `change_one`, seals its content again for the new topic, and sends no
  move notices. A move of a whole topic (`rename_topic`) moves its
  messages one by one, in every epoch, and only when every message in the
  topic is the relay's own and opens (at most 200). Otherwise the relay
  refuses it before it moves anything, and the topic keeps its name. A
  request that fails in the middle (a network error) leaves the messages
  already moved in the new topic; each message still opens.
- **Autotopic copies, it does not move.** A human's message in general
  chat cannot move (see above). The relay posts a sealed copy of it in
  the new topic and runs the conversation there:

      **Ann** wrote in general chat (copied by the relay: a sealed message can move only by its sender):

  followed by the text as a quote. Then it deletes the original, with the
  relay bot or, when that is refused, with the delete bot (`delete`
  block). When neither may delete it, the original stays and the relay
  posts a sealed pointer to the new topic under it. The copy and the
  pointer are sealed like every other post.

  **Attribution.** The copy has the relay as its sender of record: the
  server, the envelope and every client see the relay, and the name in
  the first line is only a claim that the relay makes. This is the
  honest form. The relay cannot seal a message as the human, and a copy
  that looked like the human's own message would claim more than any
  party can check. Trust the copy as much as you trust the relay. When
  the original is deleted, the copy is the only record of the text in
  the channel.
- **A topic that holds a human's message cannot be renamed.** The same
  copy would put the human messages after the relay's in the new topic
  and change the order of the conversation, so the relay refuses. A
  topic that autotopic made holds only relay messages until a human
  answers in it, so the rename that follows an autotopic move works.
- **Everything that comes in is opened.** Events, `/messages` reads and
  single-message reads. **Content that does not open is dropped**: the
  relay never answers, reads back or shows plaintext from a sealed
  channel, and it never sees text that it cannot authenticate.
- **Reactions are plain.** They carry no text.
- **These are refused**, because the server would see plaintext or the
  envelope cannot follow:
  - widgets (`!opts` buttons, polls): the panel is posted as text;
  - files (`send_file`, the outbox, the "answer.md" rescue upload). Files
    left in the outbox stay there; the relay logs a count and adds a notice
    to the answer. In strict mode the system prompt tells the agent that
    files are off;
  - a topic move of a human's message, or of a topic that holds one
    (`rename_topic` then fails and the topic keeps its name);
  - the topic status moves and a resolve by the relay. A sealed channel
    gets no topic status mark;
  - a move into or out of a sealed channel (archive, routes);
  - a branch out of a sealed channel into another channel (`!branch`,
    the `branch` tool, :fork_and_knife:).
- **Lists keep sealed topics in their channel.** An owner's `!inbox`,
  a view and a notify entry in another channel do not show them.
- **Messages are shorter.** One message must fit in one envelope (7000
  bytes of JSON), so the relay splits its answers at about 1100 code
  points. A longer one-shot post (a command reply) goes out as several
  messages.
- **The relay has its own sender key.** Before its first message in a
  channel and epoch, the relay posts its key bundle (the sender key,
  wrapped to every device in the stream descriptor) in the keys topic of
  the channel. The keys topic has a name that no human can type.
- **The keys topic is hidden.** The relay reads the bundles there and
  never gives them to the agent. When a message is sealed with a sender
  key that the relay does not know yet, the relay reads the keys topic
  and tries once more. If the message still does not open, it is
  dropped.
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
  named `archive_channel` is a sealed channel. With no `archive_channel`
  set, topic archiving is off in strict mode (the default archive channel
  is not sealed). A `declassify` block stops the relay too, unless
  `"allow_declassify": true` is set.
- **Run time.** The relay refuses, and logs without content (only ids),
  every call that would reach an unsealed target: a post, edit, topic
  move, topic delete, typing notice or reaction outside a sealed
  channel, every direct message (owner notices and update offers
  included), and every upload. The large-file upload paths are off.
- A device that does not open, or a sealed channel with no stream
  descriptor, stops the relay, in strict mode and out of it.
- The `file` device backend stops the relay in strict mode, as does a
  key that cannot be held in locked memory or a process whose core dumps
  cannot be turned off.
- **`zulip-acp check-config` checks the same rules without the server**
  (and so does every start and reload): it lists every problem at once —
  each unsealed channel, view, notice, route or archive target, `dms`,
  `files.public_url`, a declassify without `allow_declassify` or into a
  sealed channel, and the `file` backend, and a missing or too-open device key file or a missing descriptor — and exits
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
| Topic moves of the relay's own messages (autotopic copy, rename) | sealed again, current epoch | sealed again, current epoch |
| Topic moves of a human's message; status marks, resolve, archive, routes | refused | refused |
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

## Threat model

The full threat model is in the
[zulip-seal README](https://github.com/kfet/zulip-seal#threat-model).
In short:

**Protected against**

- **The Zulip server and its operator.** They store and route only
  ciphertext, topic tokens, key bundles and metadata.
- **Harvest now, decrypt later.** Every key that crosses the server (a
  key bundle) is wrapped with a hybrid KEM: P-256 and ML-KEM-768. A
  future quantum computer that breaks P-256 must also break ML-KEM-768 to
  open a recorded bundle. Message bodies use 256-bit keys
  (XChaCha20-Poly1305).
- **Theft of the relay host's disk.** With the `tpm` or `se` backend, the
  device key file holds only blobs that open on that machine. No file
  holds a usable private key.

**What stays in the relay's memory** while it runs (root or a debugger on
the host can read it):

- the topic keys of the loaded epochs, the relay's own sender keys and
  the sender keys that it opened (in locked memory);
- message plaintext while the relay handles it;
- for one bundle at a time: the ML-KEM seed of the `tpm` backend (and of
  the `se` backend before macOS 26), zeroed after use. The P-256 private
  key never leaves the TPM or the Secure Enclave.

**Not protected against**

- **Forgery inside an epoch.** Messages are not signed. Any recipient
  device can make a message that the others accept. Keep the public keys
  and the descriptors off the Zulip server.
- Metadata: who posts when, message sizes, which messages share a topic.
- A compromised party, and root on the relay host while the relay runs.
- No forward secrecy inside an epoch. Rotate epochs.

## Set up

1. **Device.** Make a device key pair for the relay with the `keygen`
   command of zlite-relay (v0.2.0 or later), with the `tpm` backend on
   Linux or the `se` backend on macOS:

       zlite-bridge keygen -backend tpm -out relay.key

   The key file holds only hardware-bound blobs. The command prints the
   public key (`zpk1.…`); `zlite-bridge pubkey` prints it again. Give it
   to whoever makes the stream descriptor.
2. **Descriptor.** Make a stream descriptor for the channel and epoch
   that lists the public keys of every party: the relay, the edge, each
   bridge:

       zlite-bridge descriptor -stream ID -epoch 1 -out desc.json zpk1.RELAY… zpk1.EDGE…

   Pass it out of band. Never send a key or a descriptor through
   the Zulip server.
3. **Edge.** Give the edge the same descriptor and restart it.
4. **Relay.** Serve the channel and seal it, for example on Linux:

   ```json
   {
     "seal": {
       "required": true,
       "device": {
         "backend": "tpm",
         "key_file": "/path/to/device.json",
         "descriptors": ["/path/to/stream-12-epoch-1.json"]
       }
     },
     "channels": ["12"],
     "sealed_channels": [ { "channel": "12" } ]
   }
   ```

   On macOS use `"backend": "se"` and set `"helper"` to the absolute
   path of `zulip-seal-se` (a path that only its owner can write). One
   device serves every sealed channel; `descriptors` lists every epoch of
   every sealed channel.

   Give the channel by id: a sealed channel that the relay cannot find
   stops the relay at start, so that it can never serve the channel in
   plaintext. Run `zulip-acp check-config` before every reload.

## Device backends

| `backend` | Where the private keys rest | Platform |
|---|---|---|
| `tpm` | P-256 key in the TPM; ML-KEM seed sealed by the TPM. Needs `/dev/tpmrm0` (group `tss`); `tpm` sets another device | Linux |
| `se` | P-256 key in the Secure Enclave; ML-KEM key in the Secure Enclave (macOS 26 and later) or its seed sealed to it. Needs `helper` | macOS |
| `file` + `insecure: true` | both private keys in a plain file (mode 0600) | any; testing only |

`seal.required` and `check-config` refuse the `file` backend.

**Key in memory.** On Linux the keys are in `memfd_secret` pages (not in
the kernel direct map, not readable through `/proc/<pid>/mem`); on macOS
in `mlock`ed pages. The relay turns off core dumps, and on macOS denies
debugger attach (`PT_DENY_ATTACH`). A Linux relay stays dumpable, so
that `zulip-acp status` can still find it. With `seal.required`, the
relay does not start when it cannot lock the memory or turn off core
dumps.

## Rotation

Make a new descriptor (epoch N+1) when the set of parties changes, and on
a schedule. Add it to `seal.device.descriptors` on every party and
reload the relay. New messages use the newest epoch; old descriptors
stay to read history. Topic tokens change with the epoch, so a topic
continues under a new token. The relay posts a new key bundle for the
new epoch before its first message there.
