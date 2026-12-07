package signatures

import (
	"fmt"
	"net/url"
	"slices"

	"go.yaml.in/yaml/v3"
)

// entryParser gathers the problems of one entry of a signature file, a
// signature or a rule, and reads the fields both have: tags, level,
// links, metadata and examples. Every problem is kept, so one run of
// `rx signatures check` reports all of an entry's mistakes.
type entryParser struct {
	errs  []*fieldError
	fatal *fieldError
}

// fail records a problem of the entry; a wholeFile one is kept apart,
// since it refuses the file.
func (p *entryParser) fail(err *fieldError) {
	if err == nil {
		return
	}
	if err.wholeFile {
		if p.fatal == nil {
			p.fatal = err
		}
		return
	}
	p.errs = append(p.errs, err)
}

// failEach records one error at node at per message, so one run of
// `rx signatures check` lists every bad entry of a list; true when there
// was none.
func (p *entryParser) failEach(at *yaml.Node, messages []string) bool {
	for _, msg := range messages {
		p.fail(newFieldError(at, "%s", msg))
	}
	return len(messages) == 0
}

// loadErrors are the problems recorded, as errors of the entry id in
// file.
func (p *entryParser) loadErrors(file, id string) []LoadError {
	out := make([]LoadError, len(p.errs))
	for i, fe := range p.errs {
		out[i] = LoadError{File: file, Line: fe.line, ID: id, Message: fe.msg}
	}
	return out
}

// text reads a field with one of the text readers.
func (p *entryParser) text(f pair, read func(*yaml.Node, string) (string, *fieldError)) string {
	v, err := read(f.value, f.key)
	p.fail(err)
	return v
}

// The readers below take a pointer to the field they fill and leave it
// as it is, at its default, when the value is refused.

// tags reads the kebab-case tags; every tag that is not a valid name is
// an error of its own.
func (p *entryParser) tags(f pair, into *[]string) {
	tags, err := textList(f.value, f.key)
	if err != nil {
		p.fail(err)
		return
	}
	var problems []string
	for _, tag := range tags {
		if problem := nameProblem(tag); problem != "" {
			problems = append(problems, fmt.Sprintf("tag %q %s", tag, problem))
		}
	}
	if p.failEach(f.value, problems) {
		*into = tags
	}
}

// level reads one of the five levels.
func (p *entryParser) level(f pair, into *Level) {
	text := p.text(f, nonEmptyText)
	if text == "" {
		return
	}
	if !slices.Contains(Levels(), Level(text)) {
		p.fail(newFieldError(f.value, "level %q is not one of info, low, medium, high, critical", text))
		return
	}
	*into = Level(text)
}

// links reads the links: http and https URLs only, since a viewer shows
// them as links; every other link is an error of its own.
func (p *entryParser) links(f pair, into *[]string) {
	links, err := textList(f.value, f.key)
	if err != nil {
		p.fail(err)
		return
	}
	var problems []string
	for _, link := range links {
		if !isWebLink(link) {
			problems = append(problems, fmt.Sprintf("link %q is not an http or https URL", link))
		}
	}
	if p.failEach(f.value, problems) {
		*into = links
	}
}

// isWebLink reports whether link is an http or https URL with a host.
func isWebLink(link string) bool {
	u, err := url.Parse(link)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// metadata reads the text-to-text metadata map.
func (p *entryParser) metadata(f pair, into *map[string]string) {
	m, err := textMap(f.value, f.key)
	p.fail(err)
	if err == nil {
		*into = m
	}
}

// exampleTexts reads `examples: {match: [...], no_match: [...]}`. A bad
// list or an unknown key is recorded and the rest is read; false when the
// value is not a mapping of fields, and nothing of it was read.
func (p *entryParser) exampleTexts(f pair, into *Examples) bool {
	pairs, err := mappingPairs(f.value, "examples")
	if err != nil {
		p.fail(err)
		return false
	}
	for _, list := range pairs {
		texts, err := textList(list.value, "examples."+list.key)
		switch {
		case err != nil:
			p.fail(err)
		case list.key == "match":
			into.Match = texts
		case list.key == "no_match":
			into.NoMatch = texts
		default:
			p.fail(newFieldError(list.keyAt, "unknown field %q of examples: examples has match and no_match", list.key))
		}
	}
	return true
}
