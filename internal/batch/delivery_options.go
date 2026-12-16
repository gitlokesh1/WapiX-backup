package batch

// Delivery options: preset, quiet hours, media prakar pehchan,
// link rotation render, auto-stop hisaab.

import (
	"path"
	"strings"
	"time"

	// Timezone data binary ke saath bandha hai — server par
	// tzdata na ho tab bhi Asia/Kolkata jaise naam chalenge.
	_ "time/tzdata"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// presetPace preset ke delay/batch_size/rest deta hai.
func presetPace(preset string) (delayMin, delayMax, batchSize, rest int, ok bool) {
	switch preset {
	case "safe":
		return 30, 60, 20, 600, true
	case "normal":
		return 10, 25, 50, 300, true
	case "fast":
		return 3, 8, 100, 120, true
	}
	return 0, 0, 0, 0, false
}

// ApplyPreset preset (safe/normal/fast) se delay/batch_size/rest
// bharata hai — jo setting grahak ne khud di hai (non-zero) wo
// nahi badalti, preset sirf khali jagah bharata hai.
func ApplyPreset(s *store.BatchSettings) {
	delayMin, delayMax, batchSize, rest, ok := presetPace(s.Preset)
	if !ok {
		return
	}
	if s.DelayMinSeconds == 0 && s.DelayMaxSeconds == 0 {
		s.DelayMinSeconds, s.DelayMaxSeconds = delayMin, delayMax
	}
	if s.BatchSize == 0 {
		s.BatchSize = batchSize
	}
	if s.RestSeconds == 0 {
		s.RestSeconds = rest
	}
}

// ApplyPresetForce preset ki raftaar pakki lagata hai, purane
// maan badalkar — chalte batch me PATCH se preset badla jaye
// tab ke liye hai (wahan delay pehle se bhara hota hai, isliye
// ApplyPreset kuch nahi badalta tha aur preset badalna dikhawa
// ban gaya tha).
func ApplyPresetForce(s *store.BatchSettings) {
	delayMin, delayMax, batchSize, rest, ok := presetPace(s.Preset)
	if !ok {
		return
	}
	s.DelayMinSeconds, s.DelayMaxSeconds = delayMin, delayMax
	s.BatchSize, s.RestSeconds = batchSize, rest
}

// QuietUntil batata hai ki now quiet hours me hai ya nahi, aur
// hai to kab khatm hoga. start > end ho to samay aadhi raat paar
// jaata hai (22 -> 7 matlab raat 10 se subah 7 tak band).
// Timezone galat ho to quiet nahi maana jayega (API pehle hi
// jaanchti hai; worker yahan batch atka nahi sakta).
func QuietUntil(q store.BatchQuietHours, now time.Time) (bool, time.Time) {
	if !q.Enabled || q.StartHour == q.EndHour {
		return false, time.Time{}
	}
	tz := q.Timezone
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return false, time.Time{}
	}
	local := now.In(loc)
	h := local.Hour()
	in := false
	if q.StartHour < q.EndHour {
		in = h >= q.StartHour && h < q.EndHour
	} else {
		in = h >= q.StartHour || h < q.EndHour
	}
	if !in {
		return false, time.Time{}
	}
	until := time.Date(local.Year(), local.Month(), local.Day(),
		q.EndHour, 0, 0, 0, loc)
	if !until.After(local) {
		until = until.AddDate(0, 0, 1)
	}
	return true, until
}

// MediaTypeForURL URL ke extension se media prakar pehchanta hai
// (media_urls / sequence media ke liye, jahan type alag se nahi
// aata). Pehchan na ho to document — file waise hi jayegi.
func MediaTypeForURL(rawURL string) string {
	u := rawURL
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	switch strings.ToLower(path.Ext(u)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp":
		return "image"
	case ".mp4", ".mov", ".mkv", ".webm", ".3gp", ".avi":
		return "video"
	default:
		return "document"
	}
}

// renderWithLink template bharata hai, {{link}} rotation wale
// link se (links khali ho to vars wala link hi chalega).
func renderWithLink(template string, rec *store.BatchRecipient, links []string, attempted int) string {
	rendered, _ := renderWithLinkTarget(template, rec, links, attempted)
	return rendered
}

// renderWithLinkTarget renderWithLink jaisa hai, saath me chuna
// hua asal link bhi deta hai (click redirect ke liye). Template
// me {{link}} na ho to target khali milega.
func renderWithLinkTarget(template string, rec *store.BatchRecipient, links []string, attempted int) (string, string) {
	if len(links) == 0 {
		return RenderTemplate(template, rec), ""
	}
	target := links[attempted%len(links)]
	cp := *rec
	vars := make(map[string]any, len(rec.Vars)+1)
	for k, v := range rec.Vars {
		vars[k] = v
	}
	vars["link"] = target
	cp.Vars = vars
	rendered := RenderTemplate(template, &cp)
	if !strings.Contains(rendered, target) {
		return rendered, ""
	}
	return rendered, target
}

// AutoStopTriggered batata hai ki fail percent seema paar ho
// gayi hai ya nahi. auto_stop_min_sent ka matlab hai: kam se kam
// itne recipient ka nateeja (sent+failed) aa jaye tabhi jaanch
// hogi — warna pehle 1-2 fail par hi batch ruk jayega. Percent
// seema ke barabar ya upar ho to stop.
func AutoStopTriggered(s store.BatchSettings, sent, failed int) (bool, float64) {
	if s.AutoStopFailPercent <= 0 {
		return false, 0
	}
	denom := sent + failed
	if denom == 0 || denom < s.AutoStopMinSent {
		return false, 0
	}
	percent := float64(failed) * 100 / float64(denom)
	return percent >= s.AutoStopFailPercent, percent
}
