package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Save takes a consistent snapshot. Readers opening docs.json during a save
// get either the previous file or the complete replacement.
func (ix *Index) Save(dir string) error {
	ix.saveMu.Lock()
	defer ix.saveMu.Unlock()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".docs-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(ix.Docs())
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, "docs.json"))
}

func Load(dir string) (*Index, error) {
	data, err := os.ReadFile(filepath.Join(dir, "docs.json"))
	if errors.Is(err, os.ErrNotExist) {
		return NewIndex(), nil
	}
	if err != nil {
		return nil, err
	}
	var docs []Doc
	if err := json.Unmarshal(data, &docs); err != nil {
		return nil, err
	}
	if docs == nil {
		return nil, errors.New("search: expected an array of documents")
	}
	ix := NewIndex()
	for i, d := range docs {
		if d.URL == "" || ix.docs[d.URL] != nil {
			return nil, fmt.Errorf("search: missing or duplicate URL in document %d", i)
		}
		// "signed" is re-earned on every load: only a stored proof that
		// still verifies keeps it.
		if d.Signed && d.Verify() != nil {
			d.Signed = false
		} else if d.Signed {
			// Show what was signed: title and text come from the proof.
			if p, _ := pageOf(d.ContentType, d.Proof.Body, d.URL); p != nil {
				d.Title, d.Text = p.Title, p.Text
			} else {
				d.Signed = false // a type the index cannot read back
			}
		}
		ix.Add(d)
	}
	return ix, nil
}
