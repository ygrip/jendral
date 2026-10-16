package domain

import "testing"

func TestSelectorsRoundTripUnicodeAndDelimiters(t *testing.T) {
	want := JobRef{Org: "prod::é", Path: "folder/blue#green%"}
	selector, err := ParseJobSelector(want.String())
	if err != nil { t.Fatal(err) }
	if selector.Org != want.Org || selector.Path != want.Path { t.Fatalf("got %#v, want %#v", selector, want) }
	short, err := ParseJobSelector("folder/100%")
	if err != nil || short.Path != "folder/100%" { t.Fatalf("short selector = %#v, %v", short, err) }
	build := BuildRef{Org: want.Org, Job: want.Path, Number: 42}
	parsed, err := ParseBuildSelector(build.String())
	if err != nil || parsed.Org != build.Org || parsed.Job != build.Job || parsed.Number != build.Number { t.Fatalf("build = %#v, %v", parsed, err) }
}

func TestSelectorsRejectInvalidForms(t *testing.T) {
	for _, input := range []string{"", "/job", "job/", "job//child", "org::", "org::job#1"} {
		if _, err := ParseJobSelector(input); err == nil { t.Errorf("ParseJobSelector(%q) succeeded", input) }
	}
	for _, input := range []string{"job#0", "job#-1", "job", "org::job#1#2"} {
		if _, err := ParseBuildSelector(input); err == nil { t.Errorf("ParseBuildSelector(%q) succeeded", input) }
	}
}

func TestCursorBindsRequest(t *testing.T) {
	cursor := EncodeCursor("search", "work", "regression", "", "work::qa/regression", 0)
	after, _, err := DecodeCursor(cursor, "search", "work", "regression", "")
	if err != nil || after != "work::qa/regression" { t.Fatalf("DecodeCursor = %q, %v", after, err) }
	if _, _, err := DecodeCursor(cursor, "search", "work", "other", ""); err == nil { t.Fatal("cross-query cursor accepted") }
}
