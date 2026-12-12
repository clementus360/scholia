// Package usfm reads the verse text of a USFM book (the format eBible.org and
// most Bible societies publish in), keeping the Strong's numbers that \w
// markers carry.
//
// It is deliberately narrow: it returns what a reader sees in each verse, as
// segments of text, some tagged with a Strong's number. Headings, footnotes,
// cross references, introductions and alternative verse numbers are dropped.
// Psalm titles (\d) are kept, joined onto the verse that follows, which is how
// the English and French texts Scholia uses print them.
package usfm

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Segment is a run of verse text. Strongs is the raw strong="..." value of the
// \w marker the text came from (possibly several numbers, comma separated), or
// empty for untagged text.
type Segment struct {
	Text    string
	Strongs string
}

// Verse is one verse: its number and its text as segments. Joining the
// segments' Text gives the verse text, whitespace already collapsed.
type Verse struct {
	Number   int
	Segments []Segment
}

// Text returns the verse text.
func (v Verse) Text() string {
	var b strings.Builder
	for _, s := range v.Segments {
		b.WriteString(s.Text)
	}
	return b.String()
}

// Tagged reports whether any segment carries a Strong's number.
func (v Verse) Tagged() bool {
	for _, s := range v.Segments {
		if s.Strongs != "" {
			return true
		}
	}
	return false
}

// Chapter is one chapter's verses, in file order.
type Chapter struct {
	Number int
	Verses []Verse
}

// Book is a parsed USFM file. Code is the three-letter book code from \id.
type Book struct {
	Code     string
	Chapters []Chapter
}

// Markers whose whole line is not verse text: identification, titles,
// headings, introductions, chapter labels and remarks.
var lineMarkers = map[string]bool{
	"id": true, "ide": true, "h": true, "toc1": true, "toc2": true, "toc3": true, "toca1": true, "toca2": true, "toca3": true,
	"mt": true, "mt1": true, "mt2": true, "mt3": true, "mt4": true, "mte": true, "mte1": true, "mte2": true,
	"ms": true, "ms1": true, "ms2": true, "ms3": true, "mr": true,
	"s": true, "s1": true, "s2": true, "s3": true, "s4": true, "sr": true, "r": true, "sp": true, "sd": true, "sd1": true, "sd2": true,
	"rem": true, "sts": true, "cl": true, "cd": true, "restore": true, "qa": true,
	"imt": true, "imt1": true, "imt2": true, "imt3": true, "is": true, "is1": true, "is2": true, "ip": true, "ipi": true, "im": true,
	"imi": true, "ipq": true, "imq": true, "ipr": true, "iq": true, "iq1": true, "iq2": true, "iq3": true, "ib": true, "ili": true,
	"ili1": true, "ili2": true, "iot": true, "io": true, "io1": true, "io2": true, "io3": true, "ior": true, "iex": true,
	"imte": true, "ie": true, "periph": true,
}

// Character markers whose content is not verse text: notes, cross
// references, figures, and alternative or published verse numbers.
var skippedSpans = map[string]bool{
	"f": true, "fe": true, "ef": true, "x": true, "ex": true, "fig": true,
	"ca": true, "va": true, "vp": true, "cp": true, "rq": true,
}

// Parse reads one USFM book.
func Parse(r io.Reader) (Book, error) {
	raw, err := io.ReadAll(bufio.NewReader(r))
	if err != nil {
		return Book{}, err
	}
	p := parser{src: string(raw)}
	p.run()
	if p.book.Code == "" {
		return Book{}, fmt.Errorf("usfm: no \\id marker")
	}
	return p.book, p.err
}

type parser struct {
	src string
	pos int
	err error

	book    Book
	chapter *Chapter
	verse   *Verse
	// pending holds a Psalm title (\d) until the verse it belongs to starts.
	pending []Segment
	inTitle bool
}

func (p *parser) run() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c != '\\' {
			p.text(p.readText())
			continue
		}
		name, closing := p.readMarker()
		p.marker(name, closing)
	}
	p.endVerse()
}

// readText returns the text up to the next marker.
func (p *parser) readText() string {
	end := strings.IndexByte(p.src[p.pos:], '\\')
	if end < 0 {
		end = len(p.src) - p.pos
	}
	t := p.src[p.pos : p.pos+end]
	p.pos += end
	return t
}

// readMarker consumes a marker such as `\v`, `\+w` or `\w*` and the single
// space that ends an opening marker. It returns the name without `+`.
func (p *parser) readMarker() (string, bool) {
	p.pos++ // backslash
	start := p.pos
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\\' || c == '*' {
			break
		}
		p.pos++
	}
	name := strings.TrimPrefix(p.src[start:p.pos], "+")
	if p.pos < len(p.src) && p.src[p.pos] == '*' {
		p.pos++
		return name, true
	}
	if p.pos < len(p.src) && p.src[p.pos] == ' ' {
		p.pos++
	}
	return name, false
}

func (p *parser) marker(name string, closing bool) {
	if closing {
		return // the content was kept or skipped when the marker opened
	}

	switch {
	case name == "id":
		line := p.restOfLine()
		if fields := strings.Fields(line); len(fields) > 0 {
			p.book.Code = strings.ToUpper(fields[0])
		}
	case name == "c":
		p.endVerse()
		n := p.number(p.restOfLine())
		p.book.Chapters = append(p.book.Chapters, Chapter{Number: n})
		p.chapter = &p.book.Chapters[len(p.book.Chapters)-1]
		p.inTitle = false
	case name == "v":
		p.endVerse()
		p.inTitle = false
		if p.chapter == nil {
			p.restOfToken()
			return
		}
		n := p.number(p.restOfToken())
		p.verse = &Verse{Number: n}
		if title := trim(p.pending); len(title) > 0 {
			p.verse.Segments = append(p.verse.Segments, title...)
			p.verse.Segments = append(p.verse.Segments, Segment{Text: " "})
		}
		p.pending = nil
	case name == "d":
		// A Psalm title: verse text, but before \v 1. Later in a chapter
		// the marker labels a section (Psalm 119's acrostic letters in the
		// WEB), which is not part of any verse.
		p.endVerse()
		if p.chapter != nil && len(p.chapter.Verses) > 0 {
			p.restOfLine()
			return
		}
		p.inTitle = true
	case name == "w":
		p.word()
	case lineMarkers[name]:
		p.restOfLine()
	case skippedSpans[name]:
		p.skipSpan(name)
	default:
		// Paragraph and poetry markers (\p, \q1, \m, \b ...) separate text;
		// other character markers (\wj, \add, \nd ...) only style it.
		p.text(" ")
	}
}

// word reads `text|strong="G1473" ...\w*`.
func (p *parser) word() {
	end := strings.Index(p.src[p.pos:], `\`)
	if end < 0 {
		end = len(p.src) - p.pos
	}
	body := p.src[p.pos : p.pos+end]
	p.pos += end
	// The closing marker (\w* or \+w*) is consumed by the main loop.
	text, attrs, _ := strings.Cut(body, "|")
	p.add(Segment{Text: text, Strongs: attr(attrs, "strong")})
}

// attr returns one attribute's value from `strong="H0430" lemma="..."`.
func attr(attrs, key string) string {
	i := strings.Index(attrs, key+`="`)
	if i < 0 {
		return ""
	}
	rest := attrs[i+len(key)+2:]
	value, _, _ := strings.Cut(rest, `"`)
	return strings.TrimSpace(value)
}

func (p *parser) text(t string) {
	if t == "" {
		return
	}
	p.add(Segment{Text: t})
}

// add appends text to the current verse (or the pending Psalm title),
// collapsing whitespace as it goes so the segments join into clean text.
func (p *parser) add(s Segment) {
	var target *[]Segment
	switch {
	case p.verse != nil:
		target = &p.verse.Segments
	case p.inTitle:
		target = &p.pending
	default:
		return // text outside any verse: introductions, headings
	}

	s.Text = collapse(s.Text)
	if s.Text == "" {
		return
	}
	segs := *target
	if len(segs) == 0 {
		s.Text = strings.TrimLeft(s.Text, " ")
		if s.Text == "" {
			return
		}
	} else if strings.HasSuffix(segs[len(segs)-1].Text, " ") && strings.HasPrefix(s.Text, " ") {
		s.Text = s.Text[1:]
		if s.Text == "" {
			return
		}
	}
	if n := len(segs); n > 0 && s.Strongs == "" && segs[n-1].Strongs == "" {
		segs[n-1].Text += s.Text
	} else {
		segs = append(segs, s)
	}
	*target = segs
}

func (p *parser) endVerse() {
	if p.verse == nil || p.chapter == nil {
		p.verse = nil
		return
	}
	v := *p.verse
	p.verse = nil
	v.Segments = trim(v.Segments)
	if len(v.Segments) == 0 {
		return
	}
	p.chapter.Verses = append(p.chapter.Verses, v)
}

// trim removes the space at either end of a verse and any empty segment.
func trim(segs []Segment) []Segment {
	for len(segs) > 0 {
		segs[0].Text = strings.TrimLeft(segs[0].Text, " ")
		if segs[0].Text != "" {
			break
		}
		segs = segs[1:]
	}
	for len(segs) > 0 {
		last := len(segs) - 1
		segs[last].Text = strings.TrimRight(segs[last].Text, " ")
		if segs[last].Text != "" {
			break
		}
		segs = segs[:last]
	}
	return segs
}

// collapse turns every run of whitespace into one space and drops the
// pilcrow some editions print at paragraph starts.
func collapse(t string) string {
	var b strings.Builder
	space := false
	for _, r := range t {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == ' ' {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		if r == '¶' {
			// The KJV's paragraph sign: typography, not text.
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func (p *parser) restOfLine() string {
	end := strings.IndexByte(p.src[p.pos:], '\n')
	if end < 0 {
		end = len(p.src) - p.pos
	}
	line := p.src[p.pos : p.pos+end]
	p.pos += end
	return line
}

// restOfToken reads up to the next whitespace: a verse number.
func (p *parser) restOfToken() string {
	start := p.pos
	for p.pos < len(p.src) && p.src[p.pos] != ' ' && p.src[p.pos] != '\n' && p.src[p.pos] != '\r' && p.src[p.pos] != '\\' {
		p.pos++
	}
	return p.src[start:p.pos]
}

// skipSpan skips a note or similar up to its closing marker, which may be
// followed by text that belongs to the verse.
func (p *parser) skipSpan(name string) {
	for _, closer := range []string{`\` + name + `*`, `\+` + name + `*`} {
		if i := strings.Index(p.src[p.pos:], closer); i >= 0 {
			p.pos += i + len(closer)
			return
		}
	}
	// No closing marker: drop the rest of the line.
	p.restOfLine()
}

// number reads the leading integer of a chapter or verse field ("5", "5-6",
// "5a").
func (p *parser) number(field string) int {
	field = strings.TrimSpace(field)
	end := 0
	for end < len(field) && field[end] >= '0' && field[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(field[:end])
	if err != nil && p.err == nil {
		p.err = fmt.Errorf("usfm: bad number %q in %s", field, p.book.Code)
	}
	return n
}
