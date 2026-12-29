package backup

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// LDIF errors.
var (
	ErrInvalidLDIF = errors.New("invalid LDIF")
	// ErrLDIFVersion is returned for a file of another version than 1.
	ErrLDIFVersion = errors.New("the LDIF version is not 1")
	// ErrLDIFChanges is returned for a file that describes changes, not entries.
	ErrLDIFChanges = errors.New("the LDIF file holds changes, which only a running server can take (ldapmodify)")
	// ErrLDIFURL is returned for a value that is in another file.
	ErrLDIFURL = errors.New("the value is in another file")
)

// LDIFRecord is an entry of an LDIF file.
type LDIFRecord struct {
	DN         string
	Attributes []LDIFAttribute // As the file has them, names in any spelling
}

// LDIFOptions tell how to read an LDIF file.
type LDIFOptions struct {
	// ReadURL reads the value that a line such as "jpegPhoto:< file:///photo.jpg"
	// names. Without it such a line is an error, because a file from someone else
	// could name a secret file (RFC 2849, Security Considerations).
	ReadURL func(url string) ([]byte, error)
}

// ReadLDIFFile is ReadLDIF for a file that WriteLDIFFile or another program wrote.
func ReadLDIFFile(path string, options LDIFOptions, visit func(LDIFRecord) error) (err error) {
	in, err := os.Open(path) // #nosec G304 -- path is a command-line argument of the operator
	if err != nil {
		return err
	}
	defer fsutil.CloseInto(&err, in)
	reader, err := ldifReader(in)
	if err != nil {
		return err
	}
	return ReadLDIF(reader, options, visit)
}

// ldifReader returns a reader of the LDIF text in r. Compressed data starts
// with the size of its first block, at most CompressBlockSize. Four characters
// of text always form a larger number.
func ldifReader(r io.Reader) (io.Reader, error) {
	buffered := bufio.NewReader(r)
	start, err := buffered.Peek(4)
	if errors.Is(err, io.EOF) {
		return buffered, nil
	}
	if err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(start) > CompressBlockSize {
		return buffered, nil
	}
	return NewDecompressReader(buffered), nil
}

// ReadLDIF calls visit for each entry of an LDIF text (RFC 2849) in its order. An
// error in the text names the line, and an error of visit is returned unchanged.
func ReadLDIF(r io.Reader, options LDIFOptions, visit func(LDIFRecord) error) error {
	p := &ldifParser{in: bufio.NewReader(r), options: options}
	if err := p.readVersion(); err != nil {
		return p.failure(err)
	}
	for !p.ended {
		record, err := p.record()
		if err != nil {
			return p.failure(err)
		}
		if err := visit(record); err != nil {
			return err
		}
		if err := p.skipEmpty(); err != nil {
			return p.failure(err)
		}
	}
	return nil
}

// ldifParser always holds one line that is not used yet, until the text ended.
type ldifParser struct {
	in      *bufio.Reader
	options LDIFOptions
	read    int // Lines of the file

	line   string // Without its folds
	number int    // Where the line starts
	ended  bool
}

func (p *ldifParser) failure(err error) error { return fmt.Errorf("line %d: %w", p.number, err) }

// advance goes to the next line that is no comment.
func (p *ldifParser) advance() error {
	for {
		p.number = p.read + 1
		first, err := p.readLine()
		if err == io.EOF {
			p.line, p.ended = "", true
			return nil
		}
		if err != nil {
			return err
		}
		if strings.HasPrefix(first, " ") {
			return fmt.Errorf("%w: no line before this one that it could continue", ErrInvalidLDIF)
		}
		if p.line, err = p.unfold(first); err != nil {
			return err
		}
		if !strings.HasPrefix(p.line, "#") {
			return nil
		}
	}
}

// unfold adds the lines that start with a space, which continue the line. An empty
// line ends a record, so it has no such lines.
func (p *ldifParser) unfold(first string) (string, error) {
	if first == "" {
		return first, nil
	}
	var line strings.Builder
	line.WriteString(first)
	for {
		next, err := p.in.Peek(1)
		if err != nil || next[0] != ' ' {
			return line.String(), nil // The next readLine returns the error.
		}
		more, err := p.readLine()
		if err != nil {
			return "", err
		}
		line.WriteString(more[1:])
	}
}

// readLine returns the next line of the file. The last one can be without a line
// break.
func (p *ldifParser) readLine() (string, error) {
	line, err := p.in.ReadString('\n')
	if err != nil && (err != io.EOF || line == "") {
		return "", err
	}
	p.read++
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}

func (p *ldifParser) skipEmpty() error {
	for !p.ended && p.line == "" {
		if err := p.advance(); err != nil {
			return err
		}
	}
	return nil
}

// readVersion goes to the first record. The version line can be missing, because
// files of the older form have none.
func (p *ldifParser) readVersion() error {
	if err := p.skipEmpty(); err != nil || p.ended {
		return err
	}
	name, rest, _ := strings.Cut(p.line, ":")
	if !strings.EqualFold(name, "version") {
		return nil
	}
	if strings.TrimLeft(rest, " ") != "1" {
		return ErrLDIFVersion
	}
	if err := p.advance(); err != nil {
		return err
	}
	return p.skipEmpty()
}

// record reads the lines up to the next empty one.
func (p *ldifParser) record() (LDIFRecord, error) {
	first, err := p.attribute()
	if err != nil {
		return LDIFRecord{}, err
	}
	if !strings.EqualFold(first.Name, "dn") {
		return LDIFRecord{}, fmt.Errorf("%w: a record starts with its dn, not with %q", ErrInvalidLDIF, first.Name)
	}
	if !utf8.Valid(first.Value) {
		return LDIFRecord{}, fmt.Errorf("%w: the dn is not UTF-8", ErrInvalidLDIF)
	}
	record := LDIFRecord{DN: string(first.Value)}
	for {
		if err := p.advance(); err != nil {
			return LDIFRecord{}, err
		}
		if p.line == "" {
			return record, nil
		}
		attribute, err := p.attribute()
		if err != nil {
			return LDIFRecord{}, err
		}
		if err := checkLDIFName(attribute.Name); err != nil {
			return LDIFRecord{}, err
		}
		record.Attributes = append(record.Attributes, attribute)
	}
}

// checkLDIFName refuses the names with another meaning than that of an attribute.
func checkLDIFName(name string) error {
	switch strings.ToLower(name) {
	case "changetype", "control":
		return ErrLDIFChanges
	case "dn", "version":
		return fmt.Errorf("%w: %s within a record, an empty line must separate the records", ErrInvalidLDIF, name)
	}
	return nil
}

func (p *ldifParser) attribute() (LDIFAttribute, error) {
	name, rest, found := strings.Cut(p.line, ":")
	if !found || name == "" {
		return LDIFAttribute{}, fmt.Errorf("%w: the line has no name and colon", ErrInvalidLDIF)
	}
	value, err := p.value(rest)
	return LDIFAttribute{Name: name, Value: value}, err
}

// value reads what comes after the first colon. Only the spaces before a value are
// no part of it.
func (p *ldifParser) value(text string) ([]byte, error) {
	if encoded, is := strings.CutPrefix(text, ":"); is {
		value, err := base64.StdEncoding.Strict().DecodeString(strings.Trim(encoded, " "))
		if err != nil {
			return nil, fmt.Errorf("%w: wrong base64 value: %w", ErrInvalidLDIF, err)
		}
		return value, nil
	}
	if address, is := strings.CutPrefix(text, "<"); is {
		if p.options.ReadURL == nil {
			return nil, ErrLDIFURL
		}
		return p.options.ReadURL(strings.Trim(address, " "))
	}
	text = strings.TrimLeft(text, " ")
	// The RFC wants base64 for all but ASCII. Many programs write UTF-8, which is as
	// clear. Other bytes come from another character set or from a damaged file.
	if !utf8.ValidString(text) || strings.ContainsAny(text, "\x00\r") {
		return nil, fmt.Errorf("%w: the value needs base64", ErrInvalidLDIF)
	}
	return []byte(text), nil
}

// ReadFileURL reads the file that a file URL (RFC 8089) names on this computer. It is
// for LDIFOptions.ReadURL.
func ReadFileURL(address string) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidLDIF, err)
	}
	if u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") || !strings.HasPrefix(u.Path, "/") {
		return nil, fmt.Errorf("%w: %q is no file URL with a full path", ErrInvalidLDIF, address)
	}
	return os.ReadFile(u.Path)
}
