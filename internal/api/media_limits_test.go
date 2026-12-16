package api

// Limit tests: checkpoint/media concurrency seema aur
// chat-media MIME allowlist + CSP sandbox. Asal DB/WhatsApp nahi
// chhoota — seema bhari hone par jawab handler ke bhaari hisse
// (DB/body) se pehle aata hai, wahi yahan jaancha gaya hai.

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// fillSlots seema ke saare slot bhar deta hai; lautaya gaya kaam
// sab chhod deta hai (test ke baad seema saaf rahe).
func fillSlots(t *testing.T, slots *concurrencySlot) func() {
	t.Helper()
	var releases []func()
	for {
		release, ok := slots.tryAcquire()
		if !ok {
			break
		}
		releases = append(releases, release)
	}
	if len(releases) == 0 {
		t.Fatal("seema pehle se bhari hai — pichhla test slot chhodna bhool gaya")
	}
	return func() {
		for _, release := range releases {
			release()
		}
	}
}

func TestConcurrencySlotLimit(t *testing.T) {
	slots := newConcurrencySlot(2)
	r1, ok1 := slots.tryAcquire()
	r2, ok2 := slots.tryAcquire()
	if !ok1 || !ok2 {
		t.Fatal("seema ke andar jagah milni chahiye thi")
	}
	if _, ok := slots.tryAcquire(); ok {
		t.Fatal("seema se zyada jagah mil gayi")
	}
	r1()
	r1() // do baar chhodna seema nahi todta
	r3, ok := slots.tryAcquire()
	if !ok {
		t.Fatal("chhodne ke baad jagah milni chahiye thi")
	}
	if _, ok := slots.tryAcquire(); ok {
		t.Fatal("do baar chhodne se seema badh gayi")
	}
	r2()
	r3()
}

func TestCheckpointImportLimitReturns429(t *testing.T) {
	empty := fillSlots(t, checkpointSlots)
	defer empty()

	s := &server{} // DB nil hai — 429 usse pehle aana chahiye
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/instances/x/checkpoint/import", strings.NewReader(`{}`))
	req.SetPathValue("id", "x")
	rec := httptest.NewRecorder()
	s.importCheckpoint(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("seema bhari par 429 chahiye tha, mila %d: %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 par Retry-After header hona chahiye")
	}
}

func multipartUpload(t *testing.T, fileName string, data []byte) (*http.Request, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("to", "919999900001"); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/instances/x/messages/media", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, mw.FormDataContentType()
}

func TestMediaUploadLimitAndStreaming(t *testing.T) {
	dir := t.TempDir()
	s := &server{deps: Deps{Manager: session.New(nil, nil, nil, dir)}}
	data := bytes.Repeat([]byte("wapix-media-"), 100_000) // ~1.2 MiB

	// Seema bhari: body chhue bina 429, disk par kuch nahi.
	empty := fillSlots(t, mediaUploadSlots)
	req, _ := multipartUpload(t, "photo.jpg", data)
	rec := httptest.NewRecorder()
	if _, ok := s.parseMultipart(rec, req); ok {
		t.Fatal("seema bhari par upload chal gaya")
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("seema bhari par 429 chahiye tha, mila %d: %s", rec.Code, rec.Body)
	}
	empty()

	// Seema khali: upload disk par poora aur sahi utarta hai.
	req, _ = multipartUpload(t, "photo.jpg", data)
	rec = httptest.NewRecorder()
	body, ok := s.parseMultipart(rec, req)
	if !ok {
		t.Fatalf("upload fail: %d %s", rec.Code, rec.Body)
	}
	saved, err := os.ReadFile(filepath.Join(dir, body.uploadPath))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, data) {
		t.Fatalf("disk wali file alag hai: %d byte, chahiye %d", len(saved), len(data))
	}

	// 512 byte se chhoti file bhi poori utarti hai (head wala raasta).
	small := []byte("chhoti-si-file")
	req, _ = multipartUpload(t, "note.txt", small)
	rec = httptest.NewRecorder()
	body, ok = s.parseMultipart(rec, req)
	if !ok {
		t.Fatalf("chhoti upload fail: %d %s", rec.Code, rec.Body)
	}
	if saved, err := os.ReadFile(filepath.Join(dir, body.uploadPath)); err != nil ||
		!bytes.Equal(saved, small) {
		t.Fatalf("chhoti file galat utri: %q %v", saved, err)
	}
	_ = os.Remove(filepath.Join(dir, body.uploadPath))

	// Khaali file mana hai aur disk par kuch nahi bachta.
	req, _ = multipartUpload(t, "khali.jpg", nil)
	rec = httptest.NewRecorder()
	if _, ok := s.parseMultipart(rec, req); ok || rec.Code != http.StatusBadRequest {
		t.Fatalf("khaali file par 400 chahiye tha, mila ok=%v code=%d", ok, rec.Code)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("disk par sirf 1 file honi chahiye thi, mili %d", len(entries))
	}
}

func TestChatMediaHeadersAllowlist(t *testing.T) {
	cases := []struct {
		name       string
		msgType    string
		mimeType   string
		fileName   string
		full       string
		wantType   string
		wantAttach bool
	}{
		{"tasveer inline", "image", "image/jpeg", "", "/m/chat/a.jpg", "image/jpeg", false},
		{"mime me parameter", "image", "image/png; charset=binary", "", "/m/chat/a.png", "image/png", false},
		{"html image bankar", "image", "text/html", "", "/m/chat/a.jpg", "application/octet-stream", true},
		{"svg script wala", "image", "image/svg+xml", "", "/m/chat/a.svg", "application/octet-stream", true},
		{"video inline", "video", "video/mp4", "", "/m/chat/a.mp4", "video/mp4", false},
		{"audio inline", "audio", "audio/ogg; codecs=opus", "", "/m/chat/a.ogg", "audio/ogg", false},
		{"pdf document attachment", "document", "application/pdf", "report.pdf", "/m/chat/a.pdf", "application/pdf", true},
		{"html document", "document", "text/html", "page.html", "/m/chat/a.html", "application/octet-stream", true},
		{"mime khali, extension jpg", "image", "", "", "/m/chat/a.jpg", "image/jpeg", false},
		{"mime khali, extension html", "document", "", "page.html", "/m/chat/a.html", "application/octet-stream", true},
		{"anjaan prakar", "document", "application/x-msdownload", "setup.exe", "/m/chat/a.exe", "application/octet-stream", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			msg := &store.ChatMessage{Type: tc.msgType, MimeType: tc.mimeType, FileName: tc.fileName}
			setChatMediaHeaders(rec, msg, tc.full)
			h := rec.Header()
			if got := h.Get("Content-Type"); got != tc.wantType {
				t.Errorf("Content-Type %q chahiye tha, mila %q", tc.wantType, got)
			}
			if got := h.Get("Content-Security-Policy"); got != "sandbox" {
				t.Errorf("CSP sandbox chahiye tha, mila %q", got)
			}
			if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("nosniff chahiye tha, mila %q", got)
			}
			attach := strings.HasPrefix(h.Get("Content-Disposition"), "attachment")
			if attach != tc.wantAttach {
				t.Errorf("attachment=%v chahiye tha, Content-Disposition=%q",
					tc.wantAttach, h.Get("Content-Disposition"))
			}
		})
	}

	// Khatarnak file naam header nahi tod sakta.
	rec := httptest.NewRecorder()
	msg := &store.ChatMessage{Type: "document", MimeType: "text/html",
		FileName: "bura\"\r\nX-Evil: 1.html"}
	setChatMediaHeaders(rec, msg, "/m/chat/a.html")
	if cd := rec.Header().Get("Content-Disposition"); strings.ContainsAny(cd, "\r\n") ||
		strings.Contains(cd, "X-Evil: 1\"") {
		t.Fatalf("file naam ne header toda: %q", cd)
	}
}
