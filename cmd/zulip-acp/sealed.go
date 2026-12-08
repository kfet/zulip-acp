package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kfet/zulip-acp/internal/config"
	"github.com/kfet/zulip-acp/internal/handler"
	"github.com/kfet/zulip-acp/internal/sealing"
	"github.com/kfet/zulip-seal/device"
	"github.com/kfet/zulip-seal/envelope"
	"github.com/kfet/zulip-seal/secmem"
	"github.com/kfet/zulip-seal/topiccache"
)

// secretAlloc is the key allocator seam: memfd_secret memory where the
// kernel has it.
var secretAlloc = func(n int) ([]byte, func(), error) {
	b, err := secmem.New(n)
	if err != nil {
		return nil, nil, err
	}
	return b.Bytes(), b.Destroy, nil
}

// protect is the process-protection seam: no core dumps (and on macOS
// no debugger attach).
var protect = secmem.Protect

// keyAlloc holds keys in secret memory: memfd_secret on Linux, mlock'ed
// pages on macOS. Where that fails, strict mode refuses; otherwise the
// keys go to ordinary memory with a warning.
func keyAlloc(strict bool, logf func(string, ...any)) device.Alloc {
	return func(n int) ([]byte, func(), error) {
		b, free, err := secretAlloc(n)
		if err == nil {
			return b, free, nil
		}
		if strict {
			return nil, nil, fmt.Errorf("seal.required: no locked memory for the keys: %w", err)
		}
		logf("zulip-acp: WARN sealed keys are in ordinary memory: %v", err)
		return device.HeapAlloc(n)
	}
}

// ringOpener is the seam that opens the device and its descriptors.
var ringOpener = func(d config.SealDevice, strict bool, alloc device.Alloc) (*envelope.Ring, func(), error) {
	return d.Devconf().Ring(strict, alloc)
}

// openSealed opens the device, loads the stream descriptors and the
// topic cache of every sealed channel, and returns the sealed client
// over inner. It returns nil when no channel is sealed. release closes
// the device and zeroes the keys.
func openSealed(dev *config.SealDevice, chans []config.ResolvedSealed, inner sealing.Inner, self int64, strict bool, logf func(string, ...any)) (c *sealing.Client, release func(), err error) {
	if len(chans) == 0 {
		return nil, func() {}, nil
	}
	if dev == nil {
		return nil, nil, fmt.Errorf("sealed channels need seal.device")
	}
	if err := protect(); err != nil {
		if strict {
			return nil, nil, fmt.Errorf("seal.required: %w", err)
		}
		logf("zulip-acp: WARN core dumps of the sealed keys are possible: %v", err)
	}
	ring, closeRing, err := ringOpener(*dev, strict, keyAlloc(strict, logf))
	if err != nil {
		return nil, nil, fmt.Errorf("seal.device: %w", err)
	}
	defer func() {
		if err != nil {
			closeRing()
		}
	}()
	out := make([]sealing.Channel, 0, len(chans))
	for _, r := range chans {
		e, ok := ring.Current(r.StreamID)
		if !ok {
			return nil, nil, fmt.Errorf("sealed channel %d: no stream descriptor in seal.device.descriptors", r.StreamID)
		}
		for _, p := range []string{r.TopicCache, r.DonePath} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return nil, nil, fmt.Errorf("sealed channel %d: %w", r.StreamID, err)
			}
		}
		cache, err := topiccache.Load(r.TopicCache, ring)
		if err != nil {
			return nil, nil, fmt.Errorf("sealed channel %d: topic cache %s: %w", r.StreamID, r.TopicCache, err)
		}
		ch := sealing.Channel{StreamID: r.StreamID, Ring: ring, Topics: cache, CachePath: r.TopicCache}
		if d := r.Declassify; d != nil {
			ch.Declassify = &sealing.Declassify{StreamID: d.StreamID, Topic: d.Topic, Emoji: d.Emoji, Owners: d.OwnerIDs, DonePath: r.DonePath}
			logf("zulip-acp: sealed channel %d: :%s: by an owner declassifies to channel %d", r.StreamID, d.Emoji, d.StreamID)
		}
		logf("zulip-acp: channel %d is SEALED (epoch %d)", r.StreamID, e)
		out = append(out, ch)
	}
	c, err = sealing.New(sealing.Config{Inner: inner, Self: self, Strict: strict, Channels: out, Logf: logf})
	if err != nil {
		return nil, nil, err
	}
	return c, closeRing, nil
}

// sealTargets lists the channels that the relay posts or moves to — view
// and notify entries, route destinations and a configured archive
// channel (archiveID 0: none) — for the strict-mode start check.
func sealTargets(views []config.ResolvedView, notifies []config.ResolvedNotify, routes map[int64]handler.Route, archiveID int64) map[string]int64 {
	out := map[string]int64{}
	for from, r := range routes {
		out[fmt.Sprintf("routes (from channel %d)", from)] = r.To
	}
	if archiveID != 0 {
		out["archive_channel"] = archiveID
	}
	for _, v := range views {
		out[v.Key] = v.StreamID
	}
	for _, n := range notifies {
		out[n.Key] = n.StreamID
	}
	return out
}

// explicitArchive is archiveID when the operator named an archive
// channel. The built-in default is a convenience: in strict mode its
// moves are refused at run time, so it need not stop the start.
func explicitArchive(cfg *config.Config, archiveID int64) int64 {
	if cfg.ArchiveChannel == nil {
		return 0
	}
	return archiveID
}
