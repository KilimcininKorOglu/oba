package backup

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"time"
)

// LDIFAttribute is one line of an LDIF record: an attribute with one value.
type LDIFAttribute struct {
	Name  string
	Value []byte
}

// LDIFWriter writes entries in the form of RFC 2849.
type LDIFWriter struct {
	w       io.Writer
	entries uint64
}

// NewLDIFWriter writes the version line and returns a writer for the entries.
func NewLDIFWriter(w io.Writer) (*LDIFWriter, error) {
	_, err := io.WriteString(w, "version: 1\n")
	return &LDIFWriter{w: w}, err
}

// Write writes one entry. The names keep their spelling and their order.
func (l *LDIFWriter) Write(dn string, attributes []LDIFAttribute) error {
	l.entries++
	return l.WriteRecord(dn, attributes)
}

// WriteRecord is Write for a record that is no entry of the directory, so the
// statistics do not count it.
func (l *LDIFWriter) WriteRecord(dn string, attributes []LDIFAttribute) error {
	record := []byte("\n")
	record = appendLDIFLine(record, "dn", []byte(dn))
	for _, attribute := range attributes {
		record = appendLDIFLine(record, attribute.Name, attribute.Value)
	}
	_, err := l.w.Write(record)
	return err
}

func appendLDIFLine(line []byte, name string, value []byte) []byte {
	line = append(line, name...)
	switch {
	case len(value) == 0:
		line = append(line, ':')
	case needsBase64Encoding(value):
		line = base64.StdEncoding.AppendEncode(append(line, ":: "...), value)
	default:
		line = append(append(line, ": "...), value...)
	}
	return append(line, '\n')
}

// needsBase64Encoding tells if a value is no SAFE-STRING of RFC 2849, or ends with
// a space, which the RFC wants to be encoded too.
func needsBase64Encoding(value []byte) bool {
	if len(value) == 0 {
		return false
	}
	if bytes.IndexByte([]byte(" :<"), value[0]) >= 0 || value[len(value)-1] == ' ' {
		return true
	}
	return bytes.ContainsFunc(value, func(r rune) bool { return r < 0x20 || r > 0x7E })
}

// WriteLDIFFile creates an LDIF file with the entries that body writes. A failed
// call leaves no file, and an existing file at path stays as it was.
func WriteLDIFFile(path string, compress bool, body func(l *LDIFWriter) error) (*BackupStats, error) {
	startTime := time.Now()
	stats := &BackupStats{}
	written, err := backupWriter{
		compress: compress,
		body: func(w io.Writer) error {
			l, err := NewLDIFWriter(w)
			if err != nil {
				return err
			}
			err = body(l)
			stats.EntryCount = l.entries
			return err
		},
	}.write(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBackupFailed, err)
	}
	stats.TotalBytes = written.fileSize
	stats.CompressedBytes = written.compressedSize
	stats.Duration = time.Since(startTime)
	return stats, nil
}
