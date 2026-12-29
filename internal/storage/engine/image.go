package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/mvcc"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// ErrInvalidImage means that a stream holds no complete image.
var ErrInvalidImage = errors.New("invalid database image")

// maxImagePart limits one part of an image in a stream. A part is about
// imageBatchSize long, or holds one larger entry.
const maxImagePart = 512 * 1024 * 1024

// Image is the committed content of a database at one moment: all entries and
// named values. Later transactions do not change it.
type Image struct {
	changes []walChange

	// decrypt turns the stored form of an entry into the plain one. It is nil
	// when the image came from a stream, which is always plain.
	decrypt func([]byte) ([]byte, error)
}

// Image returns the present content.
func (db *ObaDB) Image() (*Image, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed {
		return nil, ErrDatabaseClosed
	}
	// No commit can come between the entries and the values.
	db.commitMu.Lock()
	defer db.commitMu.Unlock()
	return &Image{changes: db.committedState(), decrypt: db.decryptData}, nil
}

// Value returns a named value of the image.
func (i *Image) Value(name string) ([]byte, bool) {
	for _, change := range i.changes {
		if change.op == changeSetValue && change.state.DN == name {
			return bytes.Clone(change.state.Data), true
		}
	}
	return nil, false
}

// WriteTo writes the image in parts. Each part starts with its length. A part
// without content and the number of changes are the end.
func (i *Image) WriteTo(w io.Writer) (int64, error) {
	var written int64
	write := func(data []byte) error {
		n, err := w.Write(data)
		written += int64(n)
		return err
	}
	var part []byte
	for n, change := range i.changes {
		plain, err := i.plain(change)
		if err != nil {
			return written, err
		}
		part = appendChange(part, plain)
		if len(part) < imageBatchSize && n < len(i.changes)-1 {
			continue
		}
		if err := errors.Join(write(binary.AppendUvarint(nil, uint64(len(part)))), write(part)); err != nil {
			return written, err
		}
		part = part[:0]
	}
	end := binary.AppendUvarint([]byte{0}, uint64(len(i.changes)))
	return written, write(end)
}

// plain returns a change without what only this database can use.
func (i *Image) plain(change walChange) (walChange, error) {
	change.state.PageID = 0
	if change.op != changePut || i.decrypt == nil {
		return change, nil
	}
	data, err := i.decrypt(change.state.Data)
	if err != nil {
		return change, fmt.Errorf("decrypt %s: %w", change.state.DN, err)
	}
	change.state.Data = data
	return change, nil
}

// byteReader reads single bytes and nothing ahead of them.
type byteReader struct{ io.Reader }

func (r byteReader) ReadByte() (byte, error) {
	var b [1]byte
	_, err := io.ReadFull(r, b[:])
	return b[0], err
}

// ReadImage reads what WriteTo wrote.
func ReadImage(r io.Reader) (*Image, error) {
	image := &Image{}
	in := byteReader{r}
	for {
		size, err := binary.ReadUvarint(in)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidImage, err)
		}
		if size == 0 {
			break
		}
		if size > maxImagePart {
			return nil, fmt.Errorf("%w: a part of %d bytes", ErrInvalidImage, size)
		}
		// The buffer grows with the data that really arrives.
		var part bytes.Buffer
		if _, err := io.CopyN(&part, in, int64(size)); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidImage, err)
		}
		if err := image.add(part.Bytes()); err != nil {
			return nil, err
		}
	}
	count, err := binary.ReadUvarint(in)
	if err != nil || count != uint64(len(image.changes)) {
		return nil, fmt.Errorf("%w: %d changes, but the end names %d", ErrInvalidImage, len(image.changes), count)
	}
	return image, nil
}

// add reads the changes of one part. Bad content must fail here, because later
// it replaces the database.
func (i *Image) add(part []byte) error {
	for len(part) > 0 {
		change, rest, err := readChange(part)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidImage, err)
		}
		switch change.op {
		case changePut:
			if _, err := deserializeEntry(change.state.DN, change.state.Data); err != nil {
				return fmt.Errorf("%w: entry %q: %w", ErrInvalidImage, change.state.DN, err)
			}
			if _, err := radix.SplitKey(change.state.DN); err != nil {
				return fmt.Errorf("%w: entry %q: %w", ErrInvalidImage, change.state.DN, err)
			}
		case changeSetValue:
		default:
			return fmt.Errorf("%w: it holds a delete", ErrInvalidImage)
		}
		change.state.PageID = 0
		i.changes = append(i.changes, change)
		part = rest
	}
	return nil
}

// Replace makes an image the content of the database. It is durable when it
// returns, and after a crash either the old or the new content is there. No
// transaction with changes may be open. A search that runs meanwhile ends with
// ErrContentReplaced. After an error close the database: its memory and its
// files can differ until the next open.
func (db *ObaDB) Replace(image *Image) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed {
		return ErrDatabaseClosed
	}
	if db.readOnly {
		return ErrDatabaseReadOnly
	}
	db.commitMu.Lock()
	defer db.commitMu.Unlock()

	changes, err := db.stored(image)
	if err != nil {
		return err
	}
	own, _ := image.Value(SchemaValue)
	if _, err := buildSchema(own); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidImage, err)
	}
	old := db.versionStore.CommittedEntries()
	if err := db.wal.Rewrite(imageRecords(changes)); err != nil {
		return fmt.Errorf("write WAL image: %w", err)
	}
	db.dirty = false
	if err := db.loadChanges(changes); err != nil {
		return err
	}
	return db.freePages(old)
}

// freePages gives back the pages of entries that no longer exist. After a crash
// data.oba can be older than the WAL and not know some of the pages.
func (db *ObaDB) freePages(entries []mvcc.EntryState) error {
	for _, entry := range entries {
		if entry.PageID == 0 {
			continue
		}
		err := db.pageManager.FreePage(entry.PageID)
		if err != nil && !errors.Is(err, storage.ErrPageAlreadyFree) && !errors.Is(err, storage.ErrPageOutOfRange) {
			return err
		}
	}
	return nil
}

// stored returns the changes of an image in the form that this database stores.
func (db *ObaDB) stored(image *Image) ([]walChange, error) {
	changes := make([]walChange, len(image.changes))
	for i, change := range image.changes {
		plain, err := image.plain(change)
		if err != nil {
			return nil, err
		}
		if plain.op == changePut {
			if plain.state.Data, err = db.encryptData(plain.state.Data); err != nil {
				return nil, err
			}
		}
		changes[i] = plain
	}
	return changes, nil
}

// loadChanges replaces the content in memory and in the indexes.
func (db *ObaDB) loadChanges(changes []walChange) error {
	db.content.Add(1) // before the first change, so that no search misses it
	db.versionStore.Clear()
	db.values.clear()
	db.uids.dns = nil
	if err := db.indexManager.ClearAll(); err != nil {
		return err
	}
	for _, change := range changes {
		if change.op == changeSetValue {
			db.values.load(change)
		}
	}
	// The keys of the indexes depend on the schema.
	if err := db.loadSchema(); err != nil {
		return err
	}
	for _, change := range changes {
		if change.op == changeSetValue {
			continue
		}
		db.versionStore.LoadCommittedVersion(change.state.DN, change.state.Data, 0, 0)
		entry, err := db.indexEntry(mvcc.EntryState{DN: change.state.DN, Data: change.state.Data})
		if err != nil {
			return err
		}
		if err := db.indexManager.UpdateIndexes(nil, entry); err != nil {
			return err
		}
	}
	return db.loadTree()
}

// loadTree fills the DN tree from the version store.
func (db *ObaDB) loadTree() error {
	entries := db.versionStore.CommittedEntries()
	return db.radixTree.Load(func(yield func(radix.Location) bool) {
		for _, entry := range entries {
			if !yield(radix.Location{DN: entry.DN, PageID: entry.PageID}) {
				return
			}
		}
	})
}

var _ io.WriterTo = (*Image)(nil)
