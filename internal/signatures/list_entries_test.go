package signatures

import (
	"fmt"
	"strings"
	"testing"
)

// listErrors loads a user file of one valid signature and a signature
// bad-one whose extra lines are fields, and returns the messages of the
// errors of bad-one, in the order the catalogue lists them.
func listErrors(t *testing.T, fields string) []string {
	t.Helper()
	body := "signatures:\n" + validSignature + "  - id: bad-one\n" +
		"    name: Bad\n    group: severity\n    description: Bad.\n    regex: 'xyz'\n" + fields
	path := writeSignatureFile(t, t.TempDir(), "bad.yml", body)
	cat := loadFiles(path)
	mustLookup(t, cat, "good-one")
	if _, ok := cat.Lookup("bad-one"); ok {
		t.Errorf("%q: the bad signature loaded", fields)
	}
	var messages []string
	for _, e := range errorsOf(cat, path) {
		if e.ID == "bad-one" {
			messages = append(messages, e.Message)
		}
	}
	return messages
}

// Every bad entry of tags, links and keywords is an error of its own, in
// list order, so one run of `rx signatures check` lists all of them.
func TestLoad_EveryBadListEntryIsAnErrorOfItsOwn(t *testing.T) {
	cases := []struct {
		label  string
		fields string
		want   []string // a prefix of each message, in order
	}{
		{"links", "    links: ['ftp://a', 'https://fine.example', 'not a url']\n", []string{
			`link "ftp://a" is not an http or https URL`,
			`link "not a url" is not an http or https URL`,
		}},
		{"tags", "    tags: [Bad A, fine, Bad B]\n", []string{`tag "Bad A" `, `tag "Bad B" `}},
		{"keywords", "    keywords: [ab, long, cd]\n", []string{
			fmt.Sprintf(`keyword "ab" is shorter than %d bytes`, minKeywordBytes),
			fmt.Sprintf(`keyword "cd" is shorter than %d bytes`, minKeywordBytes),
		}},
	}
	for _, tc := range cases {
		got := listErrors(t, tc.fields)
		if len(got) != len(tc.want) {
			t.Errorf("%s: errors %q, want %d", tc.label, got, len(tc.want))
			continue
		}
		for i, prefix := range tc.want {
			if !strings.Contains(got[i], prefix) {
				t.Errorf("%s: error %d is %q, want it to hold %q", tc.label, i, got[i], prefix)
			}
		}
	}
}

// A bad link and a bad tag of one signature are both listed.
func TestLoad_ABadLinkAndABadTagAreBothListed(t *testing.T) {
	got := strings.Join(listErrors(t, "    links: ['ftp://a']\n    tags: [Bad A]\n"), "\n")
	if !strings.Contains(got, `tag "Bad A" `) || !strings.Contains(got, `link "ftp://a" `) {
		t.Errorf("errors %q, want the tag and the link", got)
	}
}
