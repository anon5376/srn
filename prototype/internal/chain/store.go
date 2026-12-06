package chain

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
)

// Store is an append-only file of every accepted block (all branches), one
// JSON block per line, in acceptance order (parents always precede children).
type Store struct {
	mu sync.Mutex
	f  *os.File
}

// OpenStore opens (creating if needed) the block file and replays it into c.
// Blocks that fail validation on replay are skipped. Returns blocks loaded.
func OpenStore(path string, c *Chain) (*Store, int, error) {
	n := 0
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var b Block
			if json.Unmarshal(sc.Bytes(), &b) != nil {
				continue
			}
			if c.Has(b.Header.Hash()) {
				continue
			}
			if c.AddBlock(&b) == nil {
				n++
			}
		}
		f.Close()
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, n, err
	}
	return &Store{f: f}, n, nil
}

// Append durably records a block.
func (s *Store) Append(b *Block) error {
	j, err := json.Marshal(b)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.f.Write(append(j, '\n')); err != nil {
		return err
	}
	return s.f.Sync()
}

func (s *Store) Close() error { return s.f.Close() }
