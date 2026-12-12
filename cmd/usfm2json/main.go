// Command usfm2json converts a USFM Bible (a folder of .usfm files, as
// eBible.org publishes them) into the JSON shape the corpus seeder reads from
// data/translations/: the scrollmapper/bible_databases layout, plus a "words"
// list on every verse that has Strong's-tagged words.
//
//	go run ./cmd/usfm2json -id KJV -in /tmp/eng-kjv2006 -out data/translations/KJV.json
//
// "words" holds [text, strong] pairs that join into the verse text; untagged
// text has an empty strong. The tags are kept exactly as the source has them:
// the seeder decides which are reliable enough to show (see
// internal/corpus/tags.go).
//
// Only the 66 books of the Protestant canon are written, in canonical order;
// eBible's front matter, glossary and deuterocanon files are skipped.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/clementus360/scholia/internal/usfm"
)

var canon = strings.Fields(`GEN EXO LEV NUM DEU JOS JDG RUT 1SA 2SA 1KI 2KI 1CH 2CH EZR NEH EST JOB PSA PRO
ECC SNG ISA JER LAM EZK DAN HOS JOL AMO OBA JON MIC NAM HAB ZEP HAG ZEC MAL
MAT MRK LUK JHN ACT ROM 1CO 2CO GAL EPH PHP COL 1TH 2TH 1TI 2TI TIT PHM HEB JAS 1PE 2PE 1JN 2JN 3JN JUD REV`)

type outVerse struct {
	Verse int         `json:"verse"`
	Text  string      `json:"text"`
	Words [][2]string `json:"words,omitempty"`
}

type outChapter struct {
	Chapter int        `json:"chapter"`
	Verses  []outVerse `json:"verses"`
}

type outBook struct {
	Name     string       `json:"name"`
	Chapters []outChapter `json:"chapters"`
}

type outBible struct {
	Translation string    `json:"translation"`
	Books       []outBook `json:"books"`
}

func main() {
	id := flag.String("id", "", "translation id, e.g. KJV")
	in := flag.String("in", "", "folder of .usfm files")
	out := flag.String("out", "", "JSON file to write")
	flag.Parse()
	if *id == "" || *in == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}

	files, err := filepath.Glob(filepath.Join(*in, "*.usfm"))
	if err != nil || len(files) == 0 {
		log.Fatalf("no .usfm files in %s", *in)
	}

	byCode := map[string]usfm.Book{}
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			log.Fatal(err)
		}
		book, err := usfm.Parse(f)
		f.Close()
		if err != nil {
			log.Fatalf("%s: %v", path, err)
		}
		byCode[book.Code] = book
	}

	bible := outBible{Translation: *id}
	verses, tagged := 0, 0
	for _, code := range canon {
		book, ok := byCode[code]
		if !ok {
			log.Printf("warning: %s has no %s", *in, code)
			continue
		}
		ob := outBook{Name: code}
		for _, ch := range book.Chapters {
			oc := outChapter{Chapter: ch.Number}
			for _, v := range ch.Verses {
				ov := outVerse{Verse: v.Number, Text: v.Text()}
				if v.Tagged() {
					ov.Words = make([][2]string, len(v.Segments))
					for i, s := range v.Segments {
						ov.Words[i] = [2]string{s.Text, s.Strongs}
					}
					tagged++
				}
				oc.Verses = append(oc.Verses, ov)
				verses++
			}
			ob.Chapters = append(ob.Chapters, oc)
		}
		bible.Books = append(bible.Books, ob)
	}

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(bible); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s: %d books, %d verses, %d with Strong's tags -> %s\n", *id, len(bible.Books), verses, tagged, *out)
}
