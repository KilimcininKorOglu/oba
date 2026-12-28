package backup

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// backupWriter writes a backup file: a header, then the data.
type backupWriter struct {
	// headerSize is the size of the header, or 0 for a file without one.
	headerSize int

	// compress compresses the data.
	compress bool

	// checksumStored takes the checksum over the bytes in the file. Otherwise
	// it covers the data before compression.
	checksumStored bool

	// body writes the data.
	body func(w io.Writer) error

	// header returns the header for the checksum and the number of bytes the
	// checksum covers. It is nil for a file without a header.
	header func(checksum uint32, written int64) ([]byte, error)
}

// writtenBackup holds the sizes of a finished backup file.
type writtenBackup struct {
	fileSize       int64
	compressedSize int64
}

// write creates the file at path. A failed backup leaves no file, and an
// existing file at path stays as it was.
func (b backupWriter) write(path string) (writtenBackup, error) {
	var result writtenBackup
	err := fsutil.WriteFileFunc(path, func(f *os.File) error {
		// The header holds the checksum, so its space is filled in at the end.
		if _, err := f.Write(make([]byte, b.headerSize)); err != nil {
			return err
		}
		sum, compressed, err := b.writeBody(f)
		if err != nil {
			return err
		}
		if err := b.writeHeader(f, sum); err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil {
			return err
		}
		result = writtenBackup{fileSize: info.Size(), compressedSize: compressed}
		return nil
	})
	return result, err
}

// writeBody writes the data to out and returns its checksum and its compressed
// size, which is 0 without compression.
func (b backupWriter) writeBody(out io.Writer) (*checksumWriter, int64, error) {
	if !b.compress {
		sum := newChecksumWriter(out)
		return sum, 0, b.body(sum)
	}

	var sum *checksumWriter
	var compressor *CompressWriter
	var w io.Writer
	if b.checksumStored {
		sum = newChecksumWriter(out)
		compressor = NewCompressWriter(sum)
		w = compressor
	} else {
		compressor = NewCompressWriter(out)
		sum = newChecksumWriter(compressor)
		w = sum
	}
	if err := b.body(w); err != nil {
		return nil, 0, err
	}
	if err := compressor.Close(); err != nil {
		return nil, 0, err
	}
	return sum, compressor.Written(), nil
}

func (b backupWriter) writeHeader(f *os.File, sum *checksumWriter) error {
	if b.header == nil {
		return nil
	}
	buf, err := b.header(sum.Checksum(), sum.Written())
	if err != nil {
		return err
	}
	_, err = f.WriteAt(buf, 0)
	return err
}

// backupHeader is a header that a backup file starts with.
type backupHeader interface {
	Deserialize(buf []byte) error
	Validate() error
}

// readHeader reads and validates a header of size bytes from the start of in.
func readHeader(in io.ReadSeeker, size int, h backupHeader) error {
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(in, buf); err != nil {
		return fmt.Errorf("read header: %w", err)
	}
	if err := h.Deserialize(buf); err != nil {
		return err
	}
	return h.Validate()
}

// backupData describes the data after the header of a backup file.
type backupData struct {
	offset         int64
	compressed     bool
	checksumStored bool
	checksum       uint32
}

// data returns the layout of the data after h. A multi-file backup takes the
// checksum over the stored bytes, the other formats over the raw data.
func (h *BackupHeader) data() backupData {
	return backupData{
		offset:         BackupHeaderSize,
		compressed:     h.IsCompressed(),
		checksumStored: h.IsMultiFile(),
		checksum:       h.Checksum,
	}
}

// data returns the layout of the data after h.
func (h *IncrementalHeader) data() backupData {
	return backupData{
		offset:     IncrementalHeaderSize,
		compressed: h.IsCompressed(),
		checksum:   h.Checksum,
	}
}

// open returns a reader of the raw data. With verify it first checks the
// checksum of all data.
func (d backupData) open(in io.ReadSeeker, verify bool) (io.Reader, error) {
	if verify {
		if err := d.verify(in); err != nil {
			return nil, err
		}
	}
	return d.reader(in, d.compressed)
}

// reader returns a reader from the start of the data.
func (d backupData) reader(in io.ReadSeeker, decompress bool) (io.Reader, error) {
	if _, err := in.Seek(d.offset, io.SeekStart); err != nil {
		return nil, err
	}
	if decompress {
		return NewDecompressReader(in), nil
	}
	return in, nil
}

// verify returns ErrChecksumMismatch when the data does not match the checksum.
func (d backupData) verify(in io.ReadSeeker) error {
	r, err := d.reader(in, d.compressed && !d.checksumStored)
	if err != nil {
		return err
	}
	sum := newChecksumWriter(io.Discard)
	if _, err := io.Copy(sum, r); err != nil {
		return fmt.Errorf("%w: %w", ErrBackupCorrupted, err)
	}
	if sum.Checksum() != d.checksum {
		return ErrChecksumMismatch
	}
	return nil
}

// checkPageSize rejects a page size that this version cannot read. The value
// comes from the backup file, so it must not reach an allocation unchecked.
func checkPageSize(size uint32) error {
	if size != storage.PageSize {
		return fmt.Errorf("%w: page size %d, want %d", ErrBackupCorrupted, size, storage.PageSize)
	}
	return nil
}

// readRecords calls fn with each record of size bytes until r ends. The record
// is valid only during the call. A record that is cut off is an error.
func readRecords(r io.Reader, size int, fn func(record []byte) error) error {
	buf := make([]byte, size)
	for {
		_, err := io.ReadFull(r, buf)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrBackupCorrupted, err)
		}
		if err := fn(buf); err != nil {
			return err
		}
	}
}
