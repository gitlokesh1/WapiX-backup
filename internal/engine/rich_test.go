package engine

// Rich-message construction tests — asal number par kuch
// nahi jaata, sirf protobuf aakar jaancha jaata hai.

import (
	"strings"
	"testing"
)

func TestBuildRichMessageLocationContactText(t *testing.T) {
	loc, err := buildRichMessage(RichMessage{
		Kind: "location", Lat: 18.35, Lng: 82.1,
		LocationName: "Dukaan", LocationAddress: "Mathili",
	})
	if err != nil {
		t.Fatal(err)
	}
	if loc.GetLocationMessage().GetDegreesLatitude() != 18.35 ||
		loc.GetLocationMessage().GetName() != "Dukaan" {
		t.Fatalf("location protobuf galat: %+v", loc.GetLocationMessage())
	}

	contact, err := buildRichMessage(RichMessage{
		Kind: "contact", ContactName: "Support Team",
		ContactPhone: "+91 99999-99999",
	})
	if err != nil {
		t.Fatal(err)
	}
	vcard := contact.GetContactMessage().GetVcard()
	if contact.GetContactMessage().GetDisplayName() != "Support Team" ||
		!strings.Contains(vcard, "waid=919999999999") ||
		!strings.Contains(vcard, "FN:Support Team") {
		t.Fatalf("contact protobuf galat: %q", vcard)
	}

	text, err := buildRichMessage(RichMessage{
		Kind: "text", Text: "Dekho https://example.com/offer",
		LinkURL: "https://example.com/offer", LinkTitle: "Offer",
		LinkDescription: "Aaj ka offer",
	})
	if err != nil {
		t.Fatal(err)
	}
	ext := text.GetExtendedTextMessage()
	if ext.GetMatchedText() != "https://example.com/offer" ||
		ext.GetTitle() != "Offer" || ext.GetDescription() != "Aaj ka offer" {
		t.Fatalf("link preview protobuf galat: %+v", ext)
	}

	if _, err := buildRichMessage(RichMessage{Kind: "contact"}); err == nil {
		t.Fatal("khali contact chal gaya")
	}
	if _, err := buildRichMessage(RichMessage{Kind: "poll"}); err == nil {
		t.Fatal("poll buildRichMessage se chal gaya (client chahiye)")
	}
}

func TestFirstURLAndPollVoteHashes(t *testing.T) {
	if got := FirstURL("dekho https://example.com/a?b=1, phir batao"); got != "https://example.com/a?b=1" {
		t.Fatalf("FirstURL galat: %q", got)
	}
	if got := FirstURL("koi link nahi"); got != "" {
		t.Fatalf("FirstURL khali hona chahiye: %q", got)
	}
	hashes := pollVoteHashes([][]byte{{0xab, 0xcd}, {0x01}})
	if len(hashes) != 2 || hashes[0] != "abcd" || hashes[1] != "01" {
		t.Fatalf("poll vote hash galat: %v", hashes)
	}
}
