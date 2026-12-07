package dht

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"srn/internal/fsx"
	"srn/internal/ident"
	"srn/internal/names"
)

func cardFile(k Key, author string) string { return k.String() + "." + author + ".card" }
func nameFile(k Key) string                { return k.String() + ".name" }

const DefaultReplicaLimit int64 = 256 << 20

// LoadReplicas runs before network admission. Recover through the same signature,
// key, size and capacity checks used for a remote STORE, without rewriting files.
func (n *Node) LoadReplicas(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if n.ReplicaLimit < 0 {
		return errors.New("dht: negative replica limit")
	}
	if n.ReplicaLimit == 0 {
		n.ReplicaLimit = DefaultReplicaLimit
	}
	history, historyErr := n.loadVersions(dir)
	if historyErr == nil {
		n.seenVersions = history
	} else {
		n.historyError("versions", historyErr)
	}
	for _, file := range files {
		ext := filepath.Ext(file.Name())
		if ext != ".card" && ext != ".name" {
			continue
		}
		path := filepath.Join(dir, file.Name())
		before, indexed := n.seenVersions[file.Name()]
		if before == unreadableVersion {
			continue
		} // retain the payload until its history can be read
		size, err := n.loadReplica(path, file)
		if errors.Is(err, errOlderReplica) {
			// An older writer could commit history before the payload. Restore
			// the signed payload for reads, keeping the higher fence for STORE.
			delete(n.seenVersions, file.Name())
			size, err = n.loadReplica(path, file)
			n.seenVersions[file.Name()] = before
		}
		if err != nil {
			n.skipReplica(path, err)
			continue
		}
		n.replicaBytes += size
		n.replicaSizes[file.Name()] = size
		// Import live replicas written by versions without a history index.
		version := n.seenVersions[file.Name()]
		if !indexed || before != version {
			if historyErr != nil {
				n.pendingVersions[file.Name()] = true
			} else {
				n.saveVersion(dir, file.Name(), version)
			}
		}
	}
	n.historyUnavailable = historyErr != nil
	n.replicaDir = dir
	return nil
}

func (n *Node) loadReplica(path string, file os.DirEntry) (int64, error) {
	info, err := file.Info()
	if err != nil {
		return 0, err
	}
	prefix, _, _ := strings.Cut(file.Name(), ".")
	var k Key
	if len(prefix) != 64 || !info.Mode().IsRegular() || info.Size() > max(MaxCardBytes, names.MaxAgentRecordBytes) {
		return 0, errors.New("invalid replica file")
	}
	if _, err := hex.Decode(k[:], []byte(prefix)); err != nil {
		return 0, err
	}
	if info.Size() > n.ReplicaLimit-n.replicaBytes {
		return 0, errors.New("replica disk limit reached")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	if filepath.Ext(path) == ".card" {
		var card ident.AgentCard
		if json.Unmarshal(b, &card) != nil || file.Name() != cardFile(k, cardID(&card).String()) || card.ValidUntil() <= now() {
			return 0, errors.New("invalid or expired card")
		}
		_, err = n.Handle(nil, "dht.store", mustJSON(map[string]any{"Key": k, "Card": &card}))
	} else {
		var r names.Record
		if json.Unmarshal(b, &r) != nil || file.Name() != nameFile(k) {
			return 0, errors.New("invalid name replica")
		}
		_, err = n.storeName(k, &r)
	}
	return int64(len(b)), err
}

func (n *Node) skipReplica(path string, reason error) {
	// A corrupt or unreadable replica must not displace a valid one. Never
	// recurse into an unexpected directory or follow a symlink.
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		reason = fmt.Errorf("%w (cleanup: %v)", reason, err)
	}
	if n.Log != nil {
		n.Log("dht_replica_files_skipped", map[string]any{"count": 1, "file": filepath.Base(path), "error": reason.Error()})
	}
}

// Caller holds storeMu and mu. Reserve space for the entire temporary file.
// The signed payload is committed first so startup can rebuild lagging history.
func (n *Node) persistReplica(name string, data []byte, version replicaVersion) error {
	path := filepath.Join(n.replicaDir, name)
	if data != nil && int64(len(data)) > n.ReplicaLimit-n.replicaBytes {
		return errors.New("dht: replica disk limit reached")
	}
	n.mu.Unlock()
	defer n.mu.Lock()
	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return errors.New("dht: non-regular replica file")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if data == nil {
		if n.pendingVersions[name] || n.historyUnavailable {
			return errors.New("dht: payload retained until history is durable")
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		n.replicaBytes -= n.replicaSizes[name]
		delete(n.replicaSizes, name)
		return nil
	}
	if err := fsx.WriteDurable(path, data); err != nil {
		// A directory sync can fail after the replacement reached disk.
		if current, statErr := os.Lstat(path); statErr == nil && current.Mode().IsRegular() {
			n.replicaBytes += current.Size() - n.replicaSizes[name]
			n.replicaSizes[name] = current.Size()
		}
		return err
	}
	n.replicaBytes += int64(len(data)) - n.replicaSizes[name]
	n.replicaSizes[name] = int64(len(data))
	n.seenVersions[name] = version // fence retries even if writing the index fails
	return n.saveVersion(n.replicaDir, name, version)
}

func (n *Node) historyError(slot string, err error) {
	if n.Log != nil {
		n.Log("dht_version_unavailable", map[string]any{"slot": slot, "error": err.Error()})
	}
}

func (n *Node) saveVersion(dir, slot string, v replicaVersion) error {
	if err := writeVersion(dir, slot, v); err != nil {
		if !n.pendingVersions[slot] {
			n.historyError(slot, err)
		}
		n.pendingVersions[slot] = true
		return err
	}
	delete(n.pendingVersions, slot)
	return nil
}

// Retry while the node serves reads. STOREs share storeMu so an old retry
// cannot overwrite a newer index. Reads do not acquire this lock.
func (n *Node) retryHistory() {
	n.storeMu.Lock()
	defer n.storeMu.Unlock()
	if n.historyUnavailable {
		disk, err := n.loadVersions(n.replicaDir)
		if err != nil {
			return
		}
		for slot, v := range disk {
			live, ok := n.seenVersions[slot]
			if !ok || v == unreadableVersion || v.Epoch > live.Epoch || v.Epoch == live.Epoch && v.Seq >= live.Seq {
				n.seenVersions[slot] = v
				delete(n.pendingVersions, slot)
			}
		}
		n.historyUnavailable = false
	}
	for slot := range n.pendingVersions {
		n.saveVersion(n.replicaDir, slot, n.seenVersions[slot])
	}
}

// Called under mu. Batch contacts appearing during the same bootstrap.
func (n *Node) contactChanged(id ident.ID) {
	if n.changedContacts == nil {
		return
	}
	n.changedContacts[id] = true
	select {
	case n.contactWake <- struct{}{}:
	default:
	}
}

// Replicate sends stored signed values to their current closest peers. A new
// contact or restarted peer only needs the subset for which it is a replica.
func (n *Node) Replicate(ctx context.Context, period time.Duration) {
	n.mu.Lock()
	n.changedContacts = make(map[ident.ID]bool)
	n.mu.Unlock()
	tick := time.NewTicker(period)
	defer tick.Stop()
	historyTick := time.NewTicker(min(period, 5*time.Second))
	defer historyTick.Stop()
	n.replicate(ctx, nil)
	for {
		select {
		case <-ctx.Done():
			return
		case <-historyTick.C:
			n.retryHistory()
		case <-tick.C:
			n.replicate(ctx, nil)
		case <-n.contactWake:
			n.mu.Lock()
			changed := n.changedContacts
			n.changedContacts = make(map[ident.ID]bool)
			n.mu.Unlock()
			n.replicate(ctx, changed)
		}
	}
}

func (n *Node) replicate(ctx context.Context, changed map[ident.ID]bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	n.mu.Lock()
	keys := make([]Key, 0, len(n.store)+len(n.nstore))
	for k := range n.store {
		keys = append(keys, k)
	}
	for k := range n.nstore {
		keys = append(keys, k)
	}
	n.mu.Unlock()
	for _, k := range keys {
		if ctx.Err() != nil {
			return
		}
		if changed == nil {
			n.lookup(ctx, k, false)
		}
		peers := n.closest(k, K)
		n.mu.Lock()
		var cards []*ident.AgentCard
		for _, c := range n.store[k] {
			if c.ValidUntil() > now() {
				cards = append(cards, c)
			}
		}
		record := n.nstore[k]
		n.mu.Unlock()
		for _, peer := range peers {
			if changed != nil && !changed[cardID(peer)] {
				continue
			}
			for _, c := range cards {
				if ctx.Err() != nil {
					return
				}
				var ack string
				n.callContext(ctx, peer, "dht.store", map[string]any{"Key": k, "Card": c}, &ack)
			}
			if record.expiry > now() {
				var ack string
				n.callContext(ctx, peer, "dht.store_name", map[string]any{"Key": k, "Record": json.RawMessage(record.data)}, &ack)
			}
		}
	}
}

// Fixed-size index entries are independent of the payload quota. Even at the
// slot limit the version data is only 56 bytes per slot.
type replicaVersion struct {
	Epoch, Seq, Expiry uint64
	Digest             [32]byte
}

// Keep a slot with unreadable history unavailable across startup. Removing
// the index could turn a transient read error into acceptance of a stale STORE.
var unreadableVersion = replicaVersion{Expiry: ^uint64(0)}

func writeVersion(dir, slot string, v replicaVersion) error {
	b, err := binary.Append(nil, binary.BigEndian, v)
	if err != nil {
		return err
	}
	return fsx.WriteDurable(filepath.Join(dir, "versions", slot), b)
}

func (n *Node) loadVersions(dir string) (map[string]replicaVersion, error) {
	versions := make(map[string]replicaVersion)
	base := filepath.Join(dir, "versions")
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		path := filepath.Join(base, entry.Name())
		if ext := filepath.Ext(entry.Name()); ext != ".card" && ext != ".name" {
			continue
		}
		var v replicaVersion
		info, err := entry.Info()
		if err == nil && (!info.Mode().IsRegular() || info.Size() != int64(binary.Size(v))) {
			err = errors.New("invalid version index entry")
		}
		if err == nil {
			var b []byte
			if b, err = os.ReadFile(path); err == nil {
				_, err = binary.Decode(b, binary.BigEndian, &v)
			}
		}
		if err != nil {
			v = unreadableVersion
			if n.Log != nil {
				n.Log("dht_version_unavailable", map[string]any{"slot": entry.Name(), "error": err.Error()})
			}
		}
		if v.Expiry <= now()-3600 {
			if err := os.Remove(path); err != nil && n.Log != nil {
				n.Log("dht_version_cleanup_failed", err.Error())
			}
			continue
		}
		if len(versions) >= MaxRecords+MaxNameRecords {
			return nil, errors.New("dht: version table full")
		}
		versions[entry.Name()] = v
	}
	return versions, nil
}

var errOlderReplica = errors.New("dht: replica version already superseded")

// Remember authenticated versions for an hour beyond their serving lifetime.
func (n *Node) checkVersion(slot string, next replicaVersion) error {
	if n.historyUnavailable {
		return errors.New("dht: version history unavailable")
	}
	cutoff := now() - 3600
	if old, ok := n.seenVersions[slot]; ok {
		if old == unreadableVersion {
			return errors.New("dht: version history unavailable")
		}
		if old.Expiry > cutoff {
			if next.Epoch < old.Epoch || next.Epoch == old.Epoch && next.Seq < old.Seq {
				return errOlderReplica
			}
			if next.Epoch == old.Epoch && next.Seq == old.Seq && next.Digest != old.Digest {
				return errors.New("dht: conflicting replica version")
			}
		}
		return nil
	}
	if len(n.seenVersions) >= MaxRecords+MaxNameRecords {
		for k, v := range n.seenVersions {
			if v.Expiry <= cutoff {
				if n.replicaDir != "" {
					if err := os.Remove(filepath.Join(n.replicaDir, "versions", k)); err != nil && !errors.Is(err, os.ErrNotExist) {
						return err
					}
				}
				delete(n.seenVersions, k)
				delete(n.pendingVersions, k)
			}
		}
		if len(n.seenVersions) >= MaxRecords+MaxNameRecords {
			return errors.New("dht: version table full")
		}
	}
	return nil
}
