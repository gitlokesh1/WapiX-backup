package api

import "testing"

func TestMediaTypeOf(t *testing.T) {
	cases := []struct {
		req  mediaRequest
		want string
		ok   bool
	}{
		{mediaRequest{Type: "image"}, "image", true},
		{mediaRequest{Type: "VIDEO"}, "video", true},
		{mediaRequest{Type: "sticker"}, "", false},
		{mediaRequest{MimeType: "image/png"}, "image", true},
		{mediaRequest{uploadMime: "audio/ogg"}, "audio", true},
		{mediaRequest{FileName: "bill.pdf"}, "document", true},
		{mediaRequest{URL: "https://example.com/a/b.mp4?x=1"}, "video", true},
		{mediaRequest{URL: "https://example.com/download"}, "document", true},
	}
	for _, c := range cases {
		got, ok := mediaTypeOf(&c.req)
		if got != c.want || ok != c.ok {
			t.Errorf("mediaTypeOf(%+v) = %q,%v; chahiye %q,%v", c.req, got, ok, c.want, c.ok)
		}
	}
}
