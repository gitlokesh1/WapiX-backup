package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Har writeError sandesh ka anuvaad hona chahiye — naya error
// jodkar anuvaad bhool jao to ye test pakad lega.
func TestEveryErrorHasTranslation(t *testing.T) {
	re := regexp.MustCompile(`writeError\(w, [^,]+,\s*"([^"]+)"`)
	reCode := regexp.MustCompile(`writeErrorCode\(w, [^,]+,\s*"[^"]+",\s*"([^"]+)"`)
	reFallback := regexp.MustCompile(`engineError\(w, err, "([^"]+)"\)`)
	// Batch validate function karan lautate hain, writeError
	// seedha nahi bulate — unke sandesh bhi anuvaad maangte hain.
	reValidate := regexp.MustCompile(`return "([^"]+)", false`)
	reConflict := regexp.MustCompile(`conflict = "([^"]+)"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, "../../cmd/server/main.go")
	seen := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		res := []*regexp.Regexp{re, reCode, reFallback}
		if strings.HasPrefix(file, "batch") {
			res = append(res, reValidate, reConflict)
		}
		for _, re := range res {
			for _, m := range re.FindAllStringSubmatch(string(src), -1) {
				msg := m[1]
				// Jodkar bane sandesh ke tukde (aakhir me khaali
				// jagah) dynamic test me jaanche jaate hain.
				if strings.HasSuffix(msg, " ") || seen[msg] {
					continue
				}
				seen[msg] = true
				for _, lang := range []string{"en", "hi", "zh"} {
					if translateError(msg, lang) == msg {
						t.Errorf("%s: %q ka %s anuvaad nahi hai", file, msg, lang)
					}
				}
			}
		}
	}
	if len(seen) < 80 {
		t.Fatalf("sirf %d error mile, scan toota lagta hai", len(seen))
	}
}

// Billing, checkpoint aur dynamic sandesh bhi teenon bhasha me.
func TestDynamicErrorTranslation(t *testing.T) {
	msgs := []string{
		"[instance_limit_reached] plan ki instance seema poori ho gayi hai",
		"[subscription_grace] subscription ki mohlat (grace) chal rahi hai — maujooda instance chalenge, naya instance subscription badhane ke baad banega",
		"[subscription_suspended] subscription band hai (suspended) — message nahi bheja ja sakta",
		"[subscription_cancelled] subscription radd hai (cancelled) — naya instance nahi ban sakta",
		"instance connected nahi hai (sthiti: disconnected) — pehle link/connect karein",
		"instance-scoped key se webhook badalna nahi ho sakta — customer key use karein",
		"instance-scoped key se billing/plan dekhna nahi ho sakta — customer key use karein",
		"passphrase galat hai ya checkpoint file kharab hai",
		"checkpoint file sahi nahi hai: table whatsmeow_device is server par nahi hai",
		"instance connected/link-pending hai — checkpoint import se pehle use disconnect karein (sthiti: connected)",
		"session: media 64 MB se bada hai",
		"session: media download par server ne 404 diya",
		"checkpoint import ho gaya hai — connect ka intezaar hai",
	}
	for _, msg := range msgs {
		en, hi, zh := translateError(msg, "en"), translateError(msg, "hi"), translateError(msg, "zh")
		if en == msg || hi == msg || zh == msg {
			t.Errorf("%q ka anuvaad adhoora: en=%q hi=%q zh=%q", msg, en, hi, zh)
		}
		if en == hi || hi == zh || en == zh {
			t.Errorf("%q ki bhashaayein alag nahi: en=%q hi=%q zh=%q", msg, en, hi, zh)
		}
	}
	// Billing code prefix bana rahe — dashboard usi se pehchanta hai.
	if got := translateError(msgs[0], "en"); !strings.HasPrefix(got, "[instance_limit_reached] ") {
		t.Errorf("billing code gayab: %q", got)
	}
}

// Middleware Accept-Language ke hisaab se error badalta hai;
// bhasha na mile to English.
func TestErrorLanguageMiddleware(t *testing.T) {
	handler := ErrorLanguage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusUnauthorized, "email ya password sahi nahi hai")
	}))
	cases := []struct{ header, want string }{
		{"hi", "ईमेल या पासवर्ड सही नहीं है"},
		{"hi-IN,hi;q=0.9", "ईमेल या पासवर्ड सही नहीं है"},
		{"zh-CN", "邮箱或密码不正确"},
		{"en", "Wrong email or password"},
		{"", "Wrong email or password"},
		{"fr", "Wrong email or password"},
	}
	for _, c := range cases {
		req := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
		if c.header != "" {
			req.Header.Set("Accept-Language", c.header)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%q: jawab JSON nahi: %v", c.header, err)
		}
		if out["error"] != c.want {
			t.Errorf("Accept-Language %q: mila %q, chahiye %q", c.header, out["error"], c.want)
		}
	}
	// X-WapiX-Language Accept-Language se upar hai.
	req := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
	req.Header.Set("Accept-Language", "en")
	req.Header.Set("X-WapiX-Language", "zh")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "邮箱或密码不正确") {
		t.Errorf("X-WapiX-Language nahi chala: %s", rec.Body.String())
	}
}
