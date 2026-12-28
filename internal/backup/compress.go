// Package backup provides backup and restore functionality for ObaDB.
package backup

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Compression constants for LZ4-style compression.
const (
	// MinMatchLength is the minimum length for a match.
	MinMatchLength = 4

	// MaxMatchLength is the maximum length for a match.
	MaxMatchLength = 255 + MinMatchLength

	// MaxOffset is the maximum offset for a match (16-bit).
	MaxOffset = 65535

	// HashTableSize is the size of the hash table for compression.
	HashTableSize = 1 << 14 // 16384 entries

	// CompressBlockSize is the size of each compression block.
	CompressBlockSize = 64 * 1024 // 64KB blocks

	// LiteralRunMask is the mask for literal run length in token.
	LiteralRunMask = 0xF0

	// MatchLengthMask is the mask for match length in token.
	MatchLengthMask = 0x0F
)

// CompressWriter wraps an io.Writer and compresses data using LZ4-style compression.
type CompressWriter struct {
	w          io.Writer
	buffer     []byte
	bufferPos  int
	hashTable  []int
	written    int64
	totalInput int64
	closed     bool
}

// NewCompressWriter creates a new compression writer.
func NewCompressWriter(w io.Writer) *CompressWriter {
	return &CompressWriter{
		w:         w,
		buffer:    make([]byte, CompressBlockSize),
		bufferPos: 0,
		hashTable: make([]int, HashTableSize),
		written:   0,
		closed:    false,
	}
}

// Write writes data to the compression buffer.
// Data is compressed and written when the buffer is full.
func (cw *CompressWriter) Write(p []byte) (n int, err error) {
	if cw.closed {
		return 0, io.ErrClosedPipe
	}

	total := 0
	for len(p) > 0 {
		// Fill buffer
		space := len(cw.buffer) - cw.bufferPos
		if space == 0 {
			// Buffer full, compress and write
			if err := cw.flushBuffer(); err != nil {
				return total, err
			}
			space = len(cw.buffer)
		}

		// Copy to buffer
		toCopy := len(p)
		if toCopy > space {
			toCopy = space
		}
		copy(cw.buffer[cw.bufferPos:], p[:toCopy])
		cw.bufferPos += toCopy
		cw.totalInput += int64(toCopy)
		p = p[toCopy:]
		total += toCopy
	}

	return total, nil
}

// flushBuffer compresses and writes the buffer contents.
func (cw *CompressWriter) flushBuffer() error {
	if cw.bufferPos == 0 {
		return nil
	}

	// Compress the buffer
	compressed := cw.compress(cw.buffer[:cw.bufferPos])

	// Write block header: original size (4 bytes) + compressed size (4 bytes)
	header := make([]byte, 8)
	binary.LittleEndian.PutUint32(header[0:4], uint32(cw.bufferPos))
	binary.LittleEndian.PutUint32(header[4:8], uint32(len(compressed)))

	if _, err := cw.w.Write(header); err != nil {
		return err
	}
	cw.written += 8

	// Write compressed data
	if _, err := cw.w.Write(compressed); err != nil {
		return err
	}
	cw.written += int64(len(compressed))

	// Reset buffer
	cw.bufferPos = 0

	// Reset hash table
	for i := range cw.hashTable {
		cw.hashTable[i] = 0
	}

	return nil
}

// Close flushes any remaining data and closes the writer.
func (cw *CompressWriter) Close() error {
	if cw.closed {
		return nil
	}
	cw.closed = true

	// Flush remaining buffer
	if err := cw.flushBuffer(); err != nil {
		return err
	}

	// Write end marker (zero-length block)
	endMarker := make([]byte, 8)
	if _, err := cw.w.Write(endMarker); err != nil {
		return err
	}
	cw.written += 8

	return nil
}

// Written returns the total compressed bytes written.
func (cw *CompressWriter) Written() int64 {
	return cw.written
}

// TotalInput returns the total uncompressed bytes received.
func (cw *CompressWriter) TotalInput() int64 {
	return cw.totalInput
}

// compress compresses data using LZ4-style algorithm.
func (cw *CompressWriter) compress(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}

	// Worst case: no compression, need space for literals
	dst := make([]byte, 0, len(src)+len(src)/255+16)

	srcPos := 0
	literalStart := 0

	for srcPos < len(src)-MinMatchLength {
		// Calculate hash for current position
		hash := cw.hash4(src[srcPos:])
		matchPos := cw.hashTable[hash]
		cw.hashTable[hash] = srcPos

		// Check for match
		if matchPos > 0 && srcPos-matchPos <= MaxOffset {
			matchLen := cw.findMatchLength(src, matchPos, srcPos)
			if matchLen >= MinMatchLength {
				// Encode literals before match
				dst = cw.encodeLiteralsAndMatch(dst, src[literalStart:srcPos], srcPos-matchPos, matchLen)

				// Advance past match
				srcPos += matchLen
				literalStart = srcPos
				continue
			}
		}

		srcPos++
	}

	// Encode remaining literals
	if literalStart < len(src) {
		dst = cw.encodeLiterals(dst, src[literalStart:])
	}

	return dst
}

// hash4 calculates a hash for 4 bytes.
func (cw *CompressWriter) hash4(data []byte) int {
	if len(data) < 4 {
		return 0
	}
	v := binary.LittleEndian.Uint32(data)
	return int((v*2654435761)>>18) & (HashTableSize - 1)
}

// findMatchLength finds the length of a match.
func (cw *CompressWriter) findMatchLength(src []byte, matchPos, srcPos int) int {
	maxLen := len(src) - srcPos
	if maxLen > MaxMatchLength {
		maxLen = MaxMatchLength
	}

	length := 0
	for length < maxLen && src[matchPos+length] == src[srcPos+length] {
		length++
	}
	return length
}

// encodeLiteralsAndMatch encodes literals followed by a match.
func (cw *CompressWriter) encodeLiteralsAndMatch(dst, literals []byte, offset, matchLen int) []byte {
	literalLen := len(literals)
	matchLenEncoded := matchLen - MinMatchLength

	// Token byte: high 4 bits = literal length, low 4 bits = match length
	token := byte(0)
	if literalLen >= 15 {
		token = 0xF0
	} else {
		token = byte(literalLen << 4)
	}
	if matchLenEncoded >= 15 {
		token |= 0x0F
	} else {
		token |= byte(matchLenEncoded)
	}
	dst = append(dst, token)

	// Extended literal length
	if literalLen >= 15 {
		remaining := literalLen - 15
		for remaining >= 255 {
			dst = append(dst, 255)
			remaining -= 255
		}
		dst = append(dst, byte(remaining))
	}

	// Literals
	dst = append(dst, literals...)

	// Offset (little-endian 16-bit)
	dst = append(dst, byte(offset), byte(offset>>8))

	// Extended match length
	if matchLenEncoded >= 15 {
		remaining := matchLenEncoded - 15
		for remaining >= 255 {
			dst = append(dst, 255)
			remaining -= 255
		}
		dst = append(dst, byte(remaining))
	}

	return dst
}

// encodeLiterals encodes only literals (no match).
func (cw *CompressWriter) encodeLiterals(dst, literals []byte) []byte {
	literalLen := len(literals)
	if literalLen == 0 {
		return dst
	}

	// Token byte: high 4 bits = literal length, low 4 bits = 0 (no match)
	token := byte(0)
	if literalLen >= 15 {
		token = 0xF0
	} else {
		token = byte(literalLen << 4)
	}
	dst = append(dst, token)

	// Extended literal length
	if literalLen >= 15 {
		remaining := literalLen - 15
		for remaining >= 255 {
			dst = append(dst, 255)
			remaining -= 255
		}
		dst = append(dst, byte(remaining))
	}

	// Literals
	dst = append(dst, literals...)

	return dst
}

// DecompressReader wraps an io.Reader and decompresses LZ4-style compressed data.
type DecompressReader struct {
	r         io.Reader
	buffer    []byte
	bufferPos int
	bufferLen int
	totalRead int64
	eof       bool
}

// NewDecompressReader creates a new decompression reader.
func NewDecompressReader(r io.Reader) *DecompressReader {
	return &DecompressReader{
		r:         r,
		buffer:    nil,
		bufferPos: 0,
		bufferLen: 0,
		totalRead: 0,
		eof:       false,
	}
}

// Read reads decompressed data.
func (dr *DecompressReader) Read(p []byte) (n int, err error) {
	if dr.eof && dr.bufferPos >= dr.bufferLen {
		return 0, io.EOF
	}

	total := 0
	for len(p) > 0 {
		// If buffer is empty, read and decompress next block
		if dr.bufferPos >= dr.bufferLen {
			if err := dr.readBlock(); err != nil {
				if err == io.EOF {
					dr.eof = true
					if total > 0 {
						return total, nil
					}
					return 0, io.EOF
				}
				return total, err
			}
		}

		// Copy from buffer
		available := dr.bufferLen - dr.bufferPos
		toCopy := len(p)
		if toCopy > available {
			toCopy = available
		}
		copy(p, dr.buffer[dr.bufferPos:dr.bufferPos+toCopy])
		dr.bufferPos += toCopy
		p = p[toCopy:]
		total += toCopy
	}

	return total, nil
}

// maxCompressedBlock is the largest size of a compressed block: a full block
// of literals with its length bytes.
const maxCompressedBlock = CompressBlockSize + CompressBlockSize/255 + 16

// readBlock reads and decompresses the next block. It returns io.EOF only at
// the end marker, so data that is cut off is an error.
func (dr *DecompressReader) readBlock() error {
	// Read block header
	header := make([]byte, 8)
	if _, err := io.ReadFull(dr.r, header); err != nil {
		return cutOff(err)
	}

	originalSize := binary.LittleEndian.Uint32(header[0:4])
	compressedSize := binary.LittleEndian.Uint32(header[4:8])

	// End marker
	if originalSize == 0 && compressedSize == 0 {
		return io.EOF
	}
	if originalSize > CompressBlockSize || compressedSize > maxCompressedBlock {
		return fmt.Errorf("%w: block of %d bytes, %d compressed", ErrBackupCorrupted, originalSize, compressedSize)
	}

	// Read compressed data
	compressed := make([]byte, compressedSize)
	if _, err := io.ReadFull(dr.r, compressed); err != nil {
		return cutOff(err)
	}

	block, err := decompressBlock(compressed, int(originalSize))
	if err != nil {
		return err
	}
	dr.buffer = block
	dr.bufferPos = 0
	dr.bufferLen = len(dr.buffer)
	dr.totalRead += int64(dr.bufferLen)

	return nil
}

// cutOff turns an end of file inside the data into io.ErrUnexpectedEOF.
func cutOff(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// errBadBlock is returned for a compressed block that does not decode to its
// original size.
var errBadBlock = fmt.Errorf("%w: invalid compressed block", ErrBackupCorrupted)

// blockDecoder decodes one LZ4-style compressed block.
type blockDecoder struct {
	src []byte
	dst []byte
}

// decompressBlock decodes src, which must decode to originalSize bytes.
func decompressBlock(src []byte, originalSize int) ([]byte, error) {
	d := &blockDecoder{src: src, dst: make([]byte, 0, originalSize)}
	for len(d.src) > 0 {
		if err := d.sequence(); err != nil {
			return nil, err
		}
	}
	if len(d.dst) != originalSize {
		return nil, errBadBlock
	}
	return d.dst, nil
}

// sequence decodes a token, its literals and, unless the block ends there, its
// match.
func (d *blockDecoder) sequence() error {
	token := d.src[0]
	d.src = d.src[1:]

	literalLen, err := d.length(int(token >> 4))
	if err != nil {
		return err
	}
	if literalLen > len(d.src) || literalLen > d.space() {
		return errBadBlock
	}
	d.dst = append(d.dst, d.src[:literalLen]...)
	d.src = d.src[literalLen:]

	if len(d.src) == 0 {
		return nil
	}
	return d.match(int(token & 0x0F))
}

// match copies earlier output. The copied range can overlap its own output.
func (d *blockDecoder) match(lengthBits int) error {
	if len(d.src) < 2 {
		return errBadBlock
	}
	offset := int(binary.LittleEndian.Uint16(d.src))
	d.src = d.src[2:]

	matchLen, err := d.length(lengthBits)
	if err != nil {
		return err
	}
	matchLen += MinMatchLength
	if offset == 0 || offset > len(d.dst) || matchLen > d.space() {
		return errBadBlock
	}
	start := len(d.dst) - offset
	for i := range matchLen {
		d.dst = append(d.dst, d.dst[start+i])
	}
	return nil
}

// length returns the length that starts with the 4 bits of a token. The value
// 15 continues in the next bytes until a byte below 255.
func (d *blockDecoder) length(bits int) (int, error) {
	if bits < 15 {
		return bits, nil
	}
	for i, b := range d.src {
		bits += int(b)
		if b != 255 {
			d.src = d.src[i+1:]
			return bits, nil
		}
	}
	return 0, errBadBlock
}

// space returns how many bytes of the original size are still missing.
func (d *blockDecoder) space() int {
	return cap(d.dst) - len(d.dst)
}

// TotalRead returns the total decompressed bytes read.
func (dr *DecompressReader) TotalRead() int64 {
	return dr.totalRead
}
