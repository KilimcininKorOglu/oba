package backup

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// readTestLDIF reads an LDIF text. Each record becomes its DN and one line for each
// value, so that a test can name what it wants.
func readTestLDIF(text string, options LDIFOptions) ([]string, error) {
	var records []string
	err := ReadLDIF(strings.NewReader(text), options, func(record LDIFRecord) error {
		lines := []string{record.DN}
		for _, attribute := range record.Attributes {
			lines = append(lines, fmt.Sprintf("%s=%q", attribute.Name, attribute.Value))
		}
		records = append(records, strings.Join(lines, "\n"))
		return nil
	})
	return records, err
}

// The texts are from the examples 1, 2 and 4 of RFC 2849, some without a part of their
// lines, and from its notes.
func TestReadLDIF(t *testing.T) {
	for name, tt := range map[string]struct {
		text string
		want []string
	}{
		"example 1": {
			"version: 1\ndn: cn=Barbara Jensen, ou=Product Development, dc=airius, dc=com\nobjectclass: top\ncn: Barbara Jensen\ncn: Babs Jensen\n" +
				"\ndn: cn=Bjorn Jensen, ou=Accounting, dc=airius, dc=com\ntelephonenumber: +1 408 555 1212\n",
			[]string{
				"cn=Barbara Jensen, ou=Product Development, dc=airius, dc=com\nobjectclass=\"top\"\ncn=\"Barbara Jensen\"\ncn=\"Babs Jensen\"",
				"cn=Bjorn Jensen, ou=Accounting, dc=airius, dc=com\ntelephonenumber=\"+1 408 555 1212\"",
			},
		},
		"example 2, a folded value": {
			"version: 1\ndn:cn=Barbara Jensen, ou=Product Development, dc=airius, dc=com\n" +
				"description:Babs is a big sailing fan, and travels extensively in sea\n rch of perfect sailing conditions.\ntitle:Product Manager, Rod and Reel Division\n",
			[]string{"cn=Barbara Jensen, ou=Product Development, dc=airius, dc=com\n" +
				"description=\"Babs is a big sailing fan, and travels extensively in search of perfect sailing conditions.\"\n" +
				"title=\"Product Manager, Rod and Reel Division\""},
		},
		"example 4, UTF-8 and options": {
			"version: 1\ndn:: b3U95Za25qWt6YOoLG89QWlyaXVz\n# dn:: ou=<JapaneseOU>,o=Airius\nou;lang-ja:: 5Za25qWt6YOo\nou;lang-en: Sales\n",
			[]string{"ou=営業部,o=Airius\nou;lang-ja=\"営業部\"\nou;lang-en=\"Sales\""},
		},
		"no version line":         {"dn: dc=com\ndc: com\n", []string{"dc=com\ndc=\"com\""}},
		"CRLF":                    {"version: 1\r\ndn: dc=c\r\n om\r\ndc: com\r\n", []string{"dc=com\ndc=\"com\""}},
		"no last line break":      {"dn: dc=com\ndc: com", []string{"dc=com\ndc=\"com\""}},
		"names in any case":       {"VERSION: 1\nDN:: ZGM9Y29t\nDC: com\n", []string{"dc=com\nDC=\"com\""}},
		"many empty lines":        {"\n\nversion: 1\n\n\ndn: dc=a\na: 1\n\n\n\ndn: dc=b\nb: 2\n\n", []string{"dc=a\na=\"1\"", "dc=b\nb=\"2\""}},
		"a folded comment":        {"dn: dc=com\n# a comment\n mail: x@example.com\ndc: com\n", []string{"dc=com\ndc=\"com\""}},
		"a comment in the record": {"dn: dc=com\ndc: com\n#\no: x\n", []string{"dc=com\ndc=\"com\"\no=\"x\""}},
		// FILL is only spaces, and only those before the value are no part of it.
		"spaces around a value": {"dn: dc=com\na:   x y  \nb:\tx\n", []string{"dc=com\na=\"x y  \"\nb=\"\\tx\""}},
		"empty values":          {"dn: dc=com\na:\nb: \nc::\n", []string{"dc=com\na=\"\"\nb=\"\"\nc=\"\""}},
		"a fold keeps spaces":   {"dn: dc=com\na: one\n  two\n", []string{"dc=com\na=\"one two\""}},
		"a colon in the value":  {"dn: dc=com\na: b: c\n", []string{"dc=com\na=\"b: c\""}},
		"plain UTF-8":           {"dn: ou=Müdürlük\na: ₺\n", []string{"ou=Müdürlük\na=\"₺\""}},
		"only comments":         {"# nothing\n\n# more\n", nil},
		"nothing":               {"", nil},
		"only the version":      {"version: 1\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readTestLDIF(tt.text, LDIFOptions{})
			testutil.NoError(t, err)
			testutil.Equal(t, "records", strings.Join(got, "\n--\n"), strings.Join(tt.want, "\n--\n"))
		})
	}
}

// A line that the reader does not understand must never disappear.
func TestReadLDIFRefusesWrongText(t *testing.T) {
	const first = "version: 1\ndn: dc=com\ndc: com\n\n" // Four lines
	for name, tt := range map[string]struct {
		text string
		line int
		want error
	}{
		"version 2":                  {"version: 2\ndn: dc=com\ndc: com\n", 1, ErrLDIFVersion},
		"version 10":                 {"version: 10\ndn: dc=com\n", 1, ErrLDIFVersion},
		"a late version":             {first + "version: 1\n", 5, ErrInvalidLDIF},
		"no dn":                      {first + "cn: lost\n", 5, ErrInvalidLDIF},
		"two entries in one record":  {first + "dn: dc=a\ndc: a\ndn: dc=b\ndc: b\n", 7, ErrInvalidLDIF},
		"no colon":                   {first + "dn: dc=a\ndc: a\nnonsense\n", 7, ErrInvalidLDIF},
		"no name":                    {first + "dn: dc=a\n: a\n", 6, ErrInvalidLDIF},
		"wrong base64":               {first + "dn: dc=a\na:: %%%\n", 6, ErrInvalidLDIF},
		"base64 without its end":     {first + "dn: dc=a\na:: YWJ\n", 6, ErrInvalidLDIF},
		"base64 with a wrong end":    {first + "dn: dc=a\na:: YWJjZF==\n", 6, ErrInvalidLDIF},
		"a fold after an empty line": {first + " dn: dc=a\n", 5, ErrInvalidLDIF},
		"a fold at the start":        {" version: 1\n", 1, ErrInvalidLDIF},
		"a dn that is no UTF-8":      {first + "dn:: /w==\n", 5, ErrInvalidLDIF},
		"a value in Latin-1":         {first + "dn: dc=a\ncn: J\xf6rg\n", 6, ErrInvalidLDIF},
		"a zero byte":                {first + "dn: dc=a\ncn: a\x00b\n", 6, ErrInvalidLDIF},
		// RFC 2849: such a record is a change, and a file holds entries or changes.
		"a change":            {first + "dn: dc=com\nchangetype: delete\n", 6, ErrLDIFChanges},
		"an added entry":      {first + "dn: dc=a\nchangetype: add\ndc: a\n", 6, ErrLDIFChanges},
		"a control":           {first + "dn: dc=com\ncontrol: 1.2.840.113556.1.4.805 true\nchangetype: delete\n", 6, ErrLDIFChanges},
		"changetype, encoded": {first + "dn: dc=com\nChangeType:: ZGVsZXRl\n", 6, ErrLDIFChanges},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readTestLDIF(tt.text, LDIFOptions{})
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if where := fmt.Sprintf("line %d: ", tt.line); !strings.HasPrefix(err.Error(), where) {
				t.Errorf("error = %q, want it to start with %q", err, where)
			}
		})
	}
}

// RFC 2849, Security Considerations: a file from somebody else can name a file with
// secrets. Only an operator who trusts the LDIF file lets it name others.
func TestLDIFReadsOtherFilesOnlyWhenAllowed(t *testing.T) {
	photo := filepath.Join(t.TempDir(), "a photo.jpg")
	testutil.NoError(t, os.WriteFile(photo, []byte{0xff, 0xd8, 0x00}, 0o600))
	text := func(url string) string { return "dn: dc=com\njpegPhoto:< " + url + "\n" }
	address := "file://" + strings.ReplaceAll(filepath.ToSlash(photo), " ", "%20")

	_, err := readTestLDIF(text(address), LDIFOptions{})
	testutil.Equal(t, "refused", errors.Is(err, ErrLDIFURL), true)

	allowed := LDIFOptions{ReadURL: ReadFileURL}
	records := testutil.Must(readTestLDIF(text(address), allowed))(t)
	testutil.Equal(t, "record", strings.Join(records, "|"), "dc=com\njpegPhoto=\"\\xff\\xd8\\x00\"")
	for _, url := range []string{
		"http://example.com/photo.jpg", "file://server.example.com/photo.jpg", "file:photo.jpg", "photo.jpg", "", "file:///no/such/file",
	} {
		if _, err := readTestLDIF(text(url), allowed); err == nil {
			t.Errorf("the value of %q was read", url)
		}
	}
}

// RFC 2849: a SAFE-STRING does not start with a space, a colon or a less-than sign and
// has only ASCII characters without NUL, LF and CR. A value that ends with a space
// should be encoded.
func TestWriteLDIF(t *testing.T) {
	var out bytes.Buffer
	l := testutil.Must(NewLDIFWriter(&out))(t)
	testutil.NoError(t, l.Write("ou=営業部,o=Airius", []LDIFAttribute{
		{"objectClass", []byte("top")}, {"plain", []byte("a: <b")}, {"empty", nil}, {"space", []byte(" x")}, {"end", []byte("x ")},
		{"colon", []byte(":x")}, {"url", []byte("<file:///x")}, {"break", []byte("a\nb")}, {"utf8", []byte("₺")}, {"photo", []byte{0xff, 0x00}},
	}))
	testutil.NoError(t, l.Write("dc=com", []LDIFAttribute{{"dc", []byte("com")}}))
	testutil.Equal(t, "text", out.String(), "version: 1\n\ndn:: b3U95Za25qWt6YOoLG89QWlyaXVz\nobjectClass: top\nplain: a: <b\nempty:\nspace:: IHg=\nend:: eCA=\n"+
		"colon:: Ong=\nurl:: PGZpbGU6Ly8veA==\nbreak:: YQpi\nutf8:: 4oK6\nphoto:: /wA=\n\ndn: dc=com\ndc: com\n")
}

// What WriteLDIFFile writes, ReadLDIFFile reads back unchanged.
func TestLDIFFileKeepsEveryValue(t *testing.T) {
	want := []LDIFAttribute{
		{"jpegPhoto", bytes.Repeat([]byte{0xff, 0x00}, 100_000)}, {"description", bytes.Repeat([]byte("a"), 100_000)},
		{"title", []byte("trailing space ")}, {"title", []byte("\ttab\r\n")}, {"o", nil}, {"cn;lang-tr", []byte("İğne")},
	}
	for _, compress := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "data.ldif")
		stats := testutil.Must(WriteLDIFFile(path, compress, func(l *LDIFWriter) error { return l.Write("dc=com", want) }))(t)
		testutil.Equal(t, "entries", stats.EntryCount, uint64(1))
		var got []LDIFAttribute
		testutil.NoError(t, ReadLDIFFile(path, LDIFOptions{}, func(record LDIFRecord) error {
			got = append(got, record.Attributes...)
			return nil
		}))
		testutil.Equal(t, "values", len(got), len(want))
		for i := range got {
			testutil.Equal(t, want[i].Name, got[i].Name == want[i].Name && bytes.Equal(got[i].Value, want[i].Value), true)
		}
	}
}

// A failed export must not look like a backup, or replace the one from before.
func TestFailedLDIFFileKeepsTheOldOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.ldif")
	testutil.NoError(t, os.WriteFile(path, []byte("old"), 0o600))
	errRead := errors.New("cannot read")
	_, err := WriteLDIFFile(path, false, func(l *LDIFWriter) error {
		return errors.Join(l.Write("dc=com", []LDIFAttribute{{"dc", []byte("com")}}), errRead)
	})
	testutil.Equal(t, "error", errors.Is(err, errRead), true)
	testutil.Equal(t, "file", string(testutil.Must(os.ReadFile(path))(t)), "old")
}
