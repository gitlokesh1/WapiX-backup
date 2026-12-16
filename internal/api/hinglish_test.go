package api

// Dikhai dene wali copy me Hinglish nahi bacha hona chahiye —
// customer ko English / हिन्दी / 中文 hi dikhe. Ye test spec
// (openapi.json ke saare word, udaharan samet), dashboard ki
// copy (web/src) aur landing/legal page gin kar pakadta hai agar
// koi Hinglish word reh jaye. Code comment chalega, isliye
// comment pehle hata diye jaate hain. Server ke andar ke error
// Hinglish me hain par bahar jaate samay middleware anuvaad
// karta hai (errors_i18n.go) — wo yahan nahi ginne jaate.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var hinglishWords = []string{
	"nahi", "karo", "bhejo", "milega", "chahiye", "zaroori",
	"suchi", "sthiti", "dukaan", "aapka", "namaste", "dobara",
	"akshar", "gupt", "poori", "sirf", "wala", "wali", "hoga",
	"karein", "dekho", "lagao", "hatao", "banao", "rakho",
	"pehle", "galat", "khali", "samay", "jaankari", "karan",
	"intezaar", "bandhi", "taiyaar", "koshish", "sahi hai",
}

var (
	reBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reHTMLComment  = regexp.MustCompile(`(?s)<!--.*?-->`)
	reLineComment  = regexp.MustCompile(`(?m)//.*$`)
)

// stripComments removes code comments so only visible
// dene wali copy gini jaye. URL ke // bacha liye jaate hain.
func stripComments(s string) string {
	s = strings.ReplaceAll(s, "https://", "https:__")
	s = strings.ReplaceAll(s, "http://", "http:__")
	s = reBlockComment.ReplaceAllString(s, " ")
	s = reHTMLComment.ReplaceAllString(s, " ")
	s = reLineComment.ReplaceAllString(s, " ")
	return s
}

func TestVisibleCopyHasNoHinglish(t *testing.T) {
	// Spec: saare word, udaharan samet.
	files := map[string]string{"openapi.json": string(openAPISpec)}
	if data, err := os.ReadFile("../../web/index.html"); err != nil {
		t.Fatalf("web/index.html padhna fail: %v", err)
	} else {
		files["../../web/index.html"] = string(data)
	}

	// Dashboard copy + landing/legal page.
	for _, dir := range []string{"../../web/src", "../../landing"} {
		err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			switch filepath.Ext(path) {
			case ".ts", ".tsx", ".html", ".css":
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				files[path] = string(data)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s padhna fail: %v", dir, err)
		}
	}

	for path, content := range files {
		lower := strings.ToLower(stripComments(content))
		for _, word := range hinglishWords {
			re := regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`)
			if loc := re.FindStringIndex(lower); loc != nil {
				start := loc[0] - 40
				if start < 0 {
					start = 0
				}
				end := loc[1] + 40
				if end > len(lower) {
					end = len(lower)
				}
				t.Errorf("%s me Hinglish word %q mila: ...%s...",
					path, word, strings.ReplaceAll(lower[start:end], "\n", " "))
			}
		}
	}
}
