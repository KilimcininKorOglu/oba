package mvcc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/cache"
)

// LoadCache loads the entries from the cache file of a version before the WAL
// images. It fails when the file is missing, damaged or older than the database.
func (vs *VersionStore) LoadCache(path string, expectedTxID uint64) error {
	data, _, err := cache.ReadFile(path, cache.TypeEntry, expectedTxID)
	if err != nil {
		return err
	}

	r := bytes.NewReader(data)
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return err
	}
	for range count {
		err := vs.loadCachedEntry(r)
		if errors.Is(err, io.EOF) {
			return nil // The count includes deleted entries, which the file leaves out.
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// loadCachedEntry loads one entry: its DN, its data and its location. It returns
// io.EOF when there are no more entries.
func (vs *VersionStore) loadCachedEntry(r *bytes.Reader) error {
	var dnLen uint16
	if err := binary.Read(r, binary.LittleEndian, &dnLen); err != nil {
		return err
	}
	dn, err := readCached(r, int64(dnLen))
	if err != nil {
		return err
	}
	var dataLen uint32
	if err := binary.Read(r, binary.LittleEndian, &dataLen); err != nil {
		return cutShort(err)
	}
	data, err := readCached(r, int64(dataLen))
	if err != nil {
		return err
	}
	var location struct {
		PageID storage.PageID
		SlotID uint16
	}
	if err := binary.Read(r, binary.LittleEndian, &location); err != nil {
		return cutShort(err)
	}
	vs.LoadCommittedVersion(string(dn), data, location.PageID, location.SlotID)
	return nil
}

func readCached(r *bytes.Reader, n int64) ([]byte, error) {
	if n > int64(r.Len()) {
		return nil, io.ErrUnexpectedEOF
	}
	data := make([]byte, n)
	_, err := io.ReadFull(r, data)
	return data, err
}

// cutShort reports an end of the file inside an entry as an error.
func cutShort(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
