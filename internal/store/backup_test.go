package store

// Backup streaming + manifest hash ke unit test — DB nahi chahiye,
// nakli section source se asal lekhak aur jaanchak chalte hain.

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

// nakliSources har section ke liye chhoti nakli row deta hai.
// customers me do row, baaki array khali, announcement bhara,
// plan_prices null — taaki dono raw haalat jaanchi jaayein.
func nakliSources() []backupSectionSource {
	sources := make([]backupSectionSource, 0, len(backupSections))
	for _, def := range backupSections {
		src := backupSectionSource{name: def.name}
		switch def.name {
		case "customers":
			src.rows = func(yield func([]byte) error) error {
				for _, row := range []string{
					`{"id":"c1","name":"Pehla"}`,
					`{"id":"c2","name":"Dusra <b> & \"quoted\""}`,
				} {
					if err := yield([]byte(row)); err != nil {
						return err
					}
				}
				return nil
			}
		case "announcement":
			src.raw = []byte(`{"text":"namaste"}`)
		case "plan_prices":
			src.raw = nil
		default:
			if def.settingKey != "" {
				src.raw = nil
			} else {
				src.rows = func(yield func([]byte) error) error { return nil }
			}
		}
		sources = append(sources, src)
	}
	return sources
}

func nakliBackup(t *testing.T) ([]byte, *BackupManifest) {
	t.Helper()
	var buf bytes.Buffer
	manifest, err := writeBackup(&buf,
		time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC), nakliSources())
	if err != nil {
		t.Fatalf("writeBackup fail: %v", err)
	}
	return buf.Bytes(), manifest
}

func TestBackupRoundTripVerify(t *testing.T) {
	raw, manifest := nakliBackup(t)
	if manifest.Algorithm != "sha256" || len(manifest.OverallSHA256) != 64 {
		t.Fatalf("manifest galat: %+v", manifest)
	}
	if got := manifest.Sections["customers"].Rows; got != 2 {
		t.Fatalf("customers rows=%d, 2 chahiye", got)
	}
	if got := manifest.Sections["announcement"].Rows; got != 1 {
		t.Fatalf("announcement rows=%d, 1 chahiye", got)
	}
	if got := manifest.Sections["plan_prices"].Rows; got != 0 {
		t.Fatalf("plan_prices rows=%d, 0 chahiye", got)
	}
	if got := manifest.TotalRows(); got != 3 {
		t.Fatalf("TotalRows=%d, 3 chahiye", got)
	}
	verified, err := VerifyBackup(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("VerifyBackup sahi file par fail: %v\n%s", err, raw)
	}
	if verified.OverallSHA256 != manifest.OverallSHA256 {
		t.Fatalf("overall hash badla: %s != %s",
			verified.OverallSHA256, manifest.OverallSHA256)
	}
	// Sajawat (indent) badalne se hash nahi tootna chahiye —
	// hash data par hai, file ki dikhaawat par nahi.
	pretty := strings.Replace(string(raw), "\n    {", "\n        {", 1)
	if _, err := VerifyBackup(strings.NewReader(pretty)); err != nil {
		t.Fatalf("indent badalne par verify fail: %v", err)
	}
}

func TestBackupTamperPakdaJaataHai(t *testing.T) {
	raw, _ := nakliBackup(t)
	cases := map[string]string{
		"row badli": strings.Replace(string(raw),
			`"Pehla"`, `"Badla"`, 1),
		"row gayab": strings.Replace(string(raw),
			",\n    {\"id\":\"c2\",\"name\":\"Dusra <b> & \\\"quoted\\\"\"}", "", 1),
		"manifest gayab (adhoori file)": string(raw[:strings.Index(string(raw), ",\n  \"manifest\"")]) + "\n}\n",
		"file beech me kati":            string(raw[:len(raw)/2]),
		"overall hash badla": strings.Replace(string(raw),
			`"overall_sha256":"`, `"overall_sha256":"0`, 1),
		"announcement badla": strings.Replace(string(raw),
			`"namaste"`, `"badla"`, 1),
		"version purana": strings.Replace(string(raw),
			`"version": 2`, `"version": 1`, 1),
		"anjaan section": strings.Replace(string(raw),
			`"manifest":`, `"chhupa_section":[],"manifest":`, 1),
		"ant me extra data": string(raw) + "{}",
		"JSON hi nahi":      "ye backup nahi hai",
	}
	for name, mutated := range cases {
		if mutated == string(raw) {
			t.Fatalf("%s: badlav laga hi nahi (test galat hai)", name)
		}
		_, err := VerifyBackup(strings.NewReader(mutated))
		if err == nil {
			t.Fatalf("%s: kharab file sahi maan li gayi", name)
		}
		if !errors.Is(err, ErrBackupCorrupt) {
			t.Fatalf("%s: error ErrBackupCorrupt nahi hai: %v", name, err)
		}
	}
}

// TestBackupStreamingLikhtaHai: pehli row dusri row bannne se
// pehle hi bahar jaani chahiye — yahi streaming ka saboot hai,
// poora backup pehle RAM me nahi banta.
func TestBackupStreamingLikhtaHai(t *testing.T) {
	var buf bytes.Buffer
	sources := nakliSources()
	for i := range sources {
		if sources[i].name != "customers" {
			continue
		}
		sources[i].rows = func(yield func([]byte) error) error {
			if err := yield([]byte(`{"id":"c1"}`)); err != nil {
				return err
			}
			// Dusri row se pehle pehli row + header buffer me
			// hona chahiye. bufio 32KB tak rok sakta hai, isliye
			// badi row bhejkar flush karwao, phir jaancho.
			big := `{"id":"c2","text":"` + strings.Repeat("x", 64*1024) + `"}`
			if err := yield([]byte(big)); err != nil {
				return err
			}
			if !strings.Contains(buf.String(), `"id":"c1"`) {
				return errors.New("pehli row abhi tak bahar nahi gayi — streaming nahi hai")
			}
			return yield([]byte(`{"id":"c3"}`))
		}
	}
	if _, err := writeBackup(&buf, time.Now().UTC(), sources); err != nil {
		t.Fatalf("streaming backup fail: %v", err)
	}
	if _, err := VerifyBackup(bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatalf("badi row wala backup verify fail: %v", err)
	}
}

// TestBackupBeechMeTooteToManifestNahi: source beech me fail ho
// to error mile aur file me manifest na ho (adhoori pehchani
// jaaye).
func TestBackupBeechMeTooteToManifestNahi(t *testing.T) {
	var buf bytes.Buffer
	sources := nakliSources()
	for i := range sources {
		if sources[i].name == "messages" {
			sources[i].rows = func(yield func([]byte) error) error {
				if err := yield([]byte(`{"id":"m1"}`)); err != nil {
					return err
				}
				return errors.New("DB beech me toota")
			}
		}
	}
	if _, err := writeBackup(&buf, time.Now().UTC(), sources); err == nil {
		t.Fatal("toote source par error nahi mila")
	}
	if strings.Contains(buf.String(), `"manifest"`) {
		t.Fatal("adhoori file me manifest chala gaya")
	}
	if _, err := VerifyBackup(bytes.NewReader(buf.Bytes())); !errors.Is(err, ErrBackupCorrupt) {
		t.Fatalf("adhoori file verify me nahi pakdi: %v", err)
	}
}
