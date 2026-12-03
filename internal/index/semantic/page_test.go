package semantic

import (
	"strings"
	"testing"
)

func TestPreparePage(t *testing.T) {
	body := "# Heading\r\n\r\nA paragraph with cafe\u0301.\r\n\r\n## Child\r\n\r\n" + strings.Repeat("a", 900)
	page, err := PreparePage(t.Context(), Page{
		Title: "Title", Type: "guide", Tags: []string{"tag"}, Description: "Description",
		Body: body, Prefix: "passage: ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := page.Inputs[0], "passage: Title\nguide\ntag\nDescription\nHeading\nA paragraph with café."; got != want {
		t.Fatalf("first model input = %q, want %q", got, want)
	}
	span := page.Windows[0]
	if got := body[span.Start:span.End]; got != "A paragraph with cafe\u0301." {
		t.Fatalf("original evidence = %q", got)
	}
	if got := page.Evidence[0]; got != "Title\n\n# Heading\n\nA paragraph with cafe\u0301." {
		t.Fatalf("winning evidence including heading = %q", got)
	}
	if len(page.Inputs) < 3 || !strings.Contains(page.Inputs[1], "Heading / Child") {
		t.Fatalf("missing heading ancestry or split long passage: %q", page.Inputs)
	}
	for _, input := range page.Inputs {
		if len([]rune(input)) > ChunkRunes {
			t.Fatal("passage exceeds model input window")
		}
	}
}
