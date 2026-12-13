package corpus

import "testing"

func TestPersonSummary(t *testing.T) {
	cases := map[[2]string]string{
		{"Nahor", "Nahor (father of Abram)"}:                                                        "Father of Abram",
		{"Elijah", "Elijah (a Tishbite who was an inhabitant of Gilead)"}:                           "A Tishbite who was an inhabitant of Gilead",
		{"Bani", "Bani(One of David's thirty-seven warriors, a Gadite ( 2 Samuel 23:36 ).)"}:        "One of David's thirty-seven warriors, a Gadite (2 Samuel 23:36)",
		{"Jamin", "Jamin- post exile levite who interpreted the law"}:                               "Post exile levite who interpreted the law",
		{"Abiel", "Abiel (of David’s Mighty Men)"}:                                                  "One of David’s Mighty Men",
		{"Paseah", "Paseah (territory of the Tribe of Issachar) Paseah is the name of two figures"}: "Territory of the Tribe of Issachar",
		// Rejected: the note is about someone else, a fragment, or not a description.
		{"Ammihud", "Ammihud (son of Ammihud)"}:                                        "",
		{"Tola", "Tola (unit)"}:                                                        "",
		{"Johanan", "Johanan (your son name was Azariah)"}:                             "",
		{"Abimelech", "A name borne by five Old Testament persons."}:                   "",
		{"Elishama", "Numbers 1:10 from the sons of Joseph In Context | Full Chapter"}: "",
		{"Moses", ""}: "",
	}
	for in, want := range cases {
		if got := personSummary(in[0], in[1]); got != want {
			t.Errorf("personSummary(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}
