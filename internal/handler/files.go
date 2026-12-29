// This file is the Zulip side of the MCP files tools (acp-kit
// relaytool: `send_file`, `list_attachments`, `fetch_attachment`).
//
//   - FilePoster: a small file arrives inline in the tool call. The
//     relay uploads it to /user_uploads with its own credentials and
//     posts the link into the calling conversation.
//   - UploadTargeter (Uploads): a large file goes from the agent's
//     client straight to a one-shot relay endpoint (internal/fileshare),
//     which forwards it to /user_uploads. Only with `files.public_url`.
//   - DownloadLinker: the attachments linked in the conversation's
//     recent messages, handed out as Zulip's temporary signed URLs. The
//     bot's credentials never leave the relay.
//   - AttachmentSaver: saves the file into inbox/ for an agent that
//     shares this filesystem. It comes first; a link is the opt-in last
//     resort (Config.PublicDownloadLinks), because it needs no login.
//
// Every method takes the broker's conversation token, which relaytool
// resolves from the MCP connection. There is no way to name another
// conversation.
package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kfet/acp-kit/command"
	"github.com/kfet/acp-kit/mcphost"
	"github.com/kfet/zulip-acp/internal/fileshare"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

const (
	// attachmentScan is how many recent messages AttachmentsIn reads.
	attachmentScan = 100
	// fetchTimeout bounds one fetch_attachment download.
	fetchTimeout = 10 * time.Minute
	// maxListed bounds the attachments AttachmentsIn returns.
	maxListed = 50
	// downloadLinkTTL is how long a temporary URL is promised to work.
	// Zulip signs it for 60 s; a margin covers the HEAD and the hop.
	downloadLinkTTL = 45 * time.Second
)

// PostFileTo satisfies command.FilePoster: it uploads f and posts a link
// to it, with the caption, into the conversation.
func (h *Handler) PostFileTo(token string, f command.OutFile) ([]string, error) {
	key, err := journal.ParseToken(token)
	if err != nil {
		return nil, err
	}
	if err := h.uploadAllowed(key); err != nil {
		return nil, err
	}
	h.outOfBand.Store(token, true)
	ctx, cancel := context.WithTimeout(context.Background(), h.cfg.ZulipCallTimeout)
	defer cancel()
	p, err := h.cfg.Client.Upload(ctx, f.Name, zulipproto.ContentType(f.Name, f.Data), bytes.NewReader(f.Data))
	if err != nil {
		return nil, fmt.Errorf("upload %s: %w", f.Name, err)
	}
	return h.postFileLink(token, f.Name, p, f.Caption)
}

// postFileLink posts `[name](path)` and the caption through the
// splitter, as every out-of-band post goes.
func (h *Handler) postFileLink(token, name, uploadPath, caption string) ([]string, error) {
	text := "[" + linkText(name) + "](" + uploadPath + ")"
	if c := strings.TrimSpace(caption); c != "" {
		text = c + "\n\n" + text
	}
	return h.PostToIDs(token, text)
}

// linkText makes a file name safe inside markdown link text.
func linkText(name string) string {
	return strings.NewReplacer("[", "(", "]", ")", "\n", " ").Replace(name)
}

// AttachmentsIn satisfies command.DownloadLinker: the `/user_uploads/…`
// links humans posted in the conversation's recent messages, newest
// first. The id is
// the upload path without its prefix.
func (h *Handler) AttachmentsIn(token string) ([]command.InboundAttachment, error) {
	key, err := journal.ParseToken(token)
	if err != nil {
		return nil, err
	}
	key = h.cfg.Journal.Current(key)
	narrow := zulipproto.TopicNarrow(key.StreamID, key.Topic)
	if key.IsDM() {
		narrow = zulipproto.DMNarrow(key.UserIDs)
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.cfg.ZulipCallTimeout)
	defer cancel()
	msgs, err := h.cfg.Client.Messages(ctx, narrow, attachmentScan, 0)
	if err != nil {
		return nil, fmt.Errorf("read the conversation: %w", err)
	}
	hosts := h.siteHosts()
	seen := map[string]bool{}
	var out []command.InboundAttachment
	for i := len(msgs) - 1; i >= 0 && len(out) < maxListed; i-- {
		// Only what a human attached. The agent can post any upload
		// path through `post`; listing it would let it read any file in
		// the realm with the bot's access.
		if _, bot := h.cfg.BotSenderIDs[msgs[i].SenderID]; bot || msgs[i].SenderID == h.cfg.BotUserID {
			continue
		}
		for _, ref := range uploadRefs(msgs[i].Content, hosts) {
			id := strings.TrimPrefix(ref.Path, zulipproto.UploadPrefix)
			if seen[id] || len(out) >= maxListed {
				continue
			}
			seen[id] = true
			out = append(out, command.InboundAttachment{ID: id, Name: ref.Name, MimeType: typeByName(ref.Name), Size: -1})
		}
	}
	return out, nil
}

// typeByName guesses a media type from a file name.
func typeByName(name string) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return zulipproto.DefaultContentType
}

// attachment finds id in the AttachmentsIn list of the conversation.
func (h *Handler) attachment(token, id string) (command.InboundAttachment, error) {
	as, err := h.AttachmentsIn(token)
	if err != nil {
		return command.InboundAttachment{}, err
	}
	for _, a := range as {
		if a.ID == id {
			return a, nil
		}
	}
	return command.InboundAttachment{}, fmt.Errorf("no attachment %q in this conversation's recent messages", id)
}

// SaveAttachment satisfies command.AttachmentSaver: it downloads one
// attachment with the bot's credentials into the conversation's inbox/,
// so `fetch_attachment` needs no link and no MCP files support in the
// agent. The id check is the one DownloadLinkFor makes.
//
// The agent asked for this one file, so MaxAttachmentBytes, the cap on
// automatic downloads, does not apply: any file Zulip accepted is fetched.
//
// It reports ok=false when the agent does not share this filesystem
// (cwd_mode "agent").
func (h *Handler) SaveAttachment(token, id string) (string, bool, error) {
	if h.cfg.AgentCwd {
		return "", false, nil
	}
	a, err := h.attachment(token, id)
	if err != nil {
		return "", false, err
	}
	key, _ := journal.ParseToken(token) // attachment has parsed it
	conv, ok := h.cfg.Journal.Lookup(key)
	if !ok {
		return "", false, errors.New("this conversation is no longer active")
	}
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	p, err := h.streamAttachment(ctx, filepath.Join(h.convDir(conv.SessionKey()), InboxDir), a.Name, zulipproto.UploadPrefix+id)
	if err != nil {
		return "", false, fmt.Errorf("save %s: %w", safeName(a.Name), err)
	}
	return p, true, nil
}

// streamAttachment downloads one upload into dir without holding it in
// memory. The file appears under its name only when it is complete.
func (h *Handler) streamAttachment(ctx context.Context, dir, name, uploadPath string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".fetch-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // fails after the rename
	sum := sha256.New()
	var size countWriter
	err = h.cfg.Client.DownloadUploadTo(ctx, uploadPath, io.MultiWriter(tmp, sum, &size))
	if err = errors.Join(err, tmp.Chmod(0o644), tmp.Close()); err != nil {
		return "", err
	}
	return placeAttachment(dir, name, int64(size),
		func(path string) bool {
			got, err := fileSum(path)
			return err == nil && bytes.Equal(got, sum.Sum(nil))
		},
		func(path string) error { return os.Rename(tmp.Name(), path) })
}

// countWriter counts the bytes written to it.
type countWriter int64

func (c *countWriter) Write(b []byte) (int, error) {
	*c += countWriter(len(b))
	return len(b), nil
}

// fileSum is the sha-256 of the file at path.
func fileSum(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	return sum.Sum(nil), err
}

// DownloadLinkFor satisfies command.DownloadLinker. The id must be one
// AttachmentsIn lists for THIS conversation, so a tool call cannot read
// an upload from elsewhere in the realm. The link is a fresh temporary
// signed URL, minted now because it expires in about a minute.
//
// Whoever holds that URL can download the file without a login, so it is
// refused unless the operator set PublicDownloadLinks.
func (h *Handler) DownloadLinkFor(token, id string) (mcphost.DownloadTarget, error) {
	if !h.cfg.PublicDownloadLinks {
		return mcphost.DownloadTarget{}, errors.New("the relay cannot save this file for you, because you do not share its disk. Download links that need no login are off (files.public_download_links)")
	}
	found, err := h.attachment(token, id)
	if err != nil {
		return mcphost.DownloadTarget{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.cfg.ZulipCallTimeout)
	defer cancel()
	now := time.Now()
	u, size, ct, err := h.cfg.Client.TemporaryUpload(ctx, zulipproto.UploadPrefix+id)
	if err != nil {
		return mcphost.DownloadTarget{}, fmt.Errorf("link %s: %w", found.Name, err)
	}
	if !strings.HasPrefix(u, "https://") {
		return mcphost.DownloadTarget{}, errors.New("the Zulip server is not on https, so it cannot hand out download links")
	}
	if mt, _, perr := mime.ParseMediaType(ct); perr == nil {
		found.MimeType = mt
	}
	return mcphost.DownloadTarget{URL: u, Name: found.Name, MimeType: found.MimeType, Size: size, ExpiresAt: now.Add(downloadLinkTTL)}, nil
}

// Uploads is the command.UploadTargeter for large `send_file` uploads,
// over the one-shot endpoint in internal/fileshare.
type Uploads struct {
	h  func() *Handler
	fs *fileshare.Server
}

// NewUploads returns an UploadTargeter. h is called at use time, so it
// may be wired before the Handler exists.
func NewUploads(h func() *Handler, fs *fileshare.Server) *Uploads {
	return &Uploads{h: h, fs: fs}
}

// UploadTargetFor mints a single-use PUT target for one file.
func (u *Uploads) UploadTargetFor(token string, spec mcphost.UploadSpec) (mcphost.UploadTarget, error) {
	if err := u.h().uploadAllowedToken(token); err != nil {
		return mcphost.UploadTarget{}, err
	}
	url, ref, exp, err := u.fs.Mint(token, fileshare.Spec{
		Name:     command.SafeFileName(spec.Name),
		MimeType: spec.MimeType,
		Size:     spec.Size,
	})
	if err != nil {
		return mcphost.UploadTarget{}, err
	}
	return mcphost.UploadTarget{URL: url, Method: "PUT", ExpiresAt: exp, Ref: ref}, nil
}

// FinishUploadFor collects what the endpoint stored for ref.
func (u *Uploads) FinishUploadFor(token string, spec mcphost.UploadSpec, ref string) (mcphost.UploadedFile, error) {
	p, size, err := u.fs.Finish(token, ref)
	if err != nil {
		return mcphost.UploadedFile{}, err
	}
	return mcphost.UploadedFile{Ref: p, Name: spec.Name, MimeType: spec.MimeType, Size: size}, nil
}

// PostUploadedTo posts the stored file's link into the conversation.
func (u *Uploads) PostUploadedTo(token string, f mcphost.UploadedFile, caption string) ([]string, error) {
	return u.h().postFileLink(token, f.Name, f.Ref, caption)
}

// UploadTargetAPI is the zlite upload-target extension of the Zulip
// client (zulipproto/uploadtargets.go).
type UploadTargetAPI interface {
	CreateUploadTarget(ctx context.Context, name string, size int64, mimeType string, ttl time.Duration) (zulipproto.UploadTarget, error)
	GetUploadTarget(ctx context.Context, token string) (zulipproto.UploadTargetStatus, error)
}

// zliteTargetTTL is how long a zlite target stays usable.
const zliteTargetTTL = 10 * time.Minute

// ZliteUploads is the command.UploadTargeter over zlite's own upload
// targets: the server mints the credential-free PUT URL, so the relay
// needs no endpoint of its own. It is preferred over Uploads.
type ZliteUploads struct {
	h       func() *Handler
	api     UploadTargetAPI
	timeout time.Duration
}

// NewZliteUploads returns an UploadTargeter. h is called at use time.
func NewZliteUploads(h func() *Handler, api UploadTargetAPI, timeout time.Duration) *ZliteUploads {
	return &ZliteUploads{h: h, api: api, timeout: timeout}
}

// UploadTargetFor asks the server for a single-use PUT URL.
func (z *ZliteUploads) UploadTargetFor(token string, spec mcphost.UploadSpec) (mcphost.UploadTarget, error) {
	if err := z.h().uploadAllowedToken(token); err != nil {
		return mcphost.UploadTarget{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), z.timeout)
	defer cancel()
	t, err := z.api.CreateUploadTarget(ctx, command.SafeFileName(spec.Name), spec.Size, spec.MimeType, zliteTargetTTL)
	if err != nil {
		return mcphost.UploadTarget{}, fmt.Errorf("upload target: %w", err)
	}
	return mcphost.UploadTarget{URL: t.URL, Method: "PUT", ExpiresAt: t.ExpiresAt, Ref: t.Token}, nil
}

// FinishUploadFor asks the server what it stored for the target. It
// fails unless the server holds a valid upload path.
func (z *ZliteUploads) FinishUploadFor(_ string, spec mcphost.UploadSpec, ref string) (mcphost.UploadedFile, error) {
	ctx, cancel := context.WithTimeout(context.Background(), z.timeout)
	defer cancel()
	st, err := z.api.GetUploadTarget(ctx, ref)
	if err != nil {
		return mcphost.UploadedFile{}, fmt.Errorf("upload status: %w", err)
	}
	if _, ok := zulipproto.UploadRest(st.Path); !ok || !strings.HasPrefix(st.Path, zulipproto.UploadPrefix) {
		return mcphost.UploadedFile{}, fmt.Errorf("the file was not uploaded (status %q)", st.Status)
	}
	return mcphost.UploadedFile{Ref: st.Path, Name: spec.Name, MimeType: spec.MimeType, Size: st.Size}, nil
}

// PostUploadedTo posts the stored file's link into the conversation.
func (z *ZliteUploads) PostUploadedTo(token string, f mcphost.UploadedFile, caption string) ([]string, error) {
	return z.h().postFileLink(token, f.Name, f.Ref, caption)
}
