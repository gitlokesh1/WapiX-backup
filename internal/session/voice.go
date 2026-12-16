package session

// Voice note ka bandobast.
//
// Dashboard MediaRecorder se voice note bhejta hai: pehle
// audio/ogg;codecs=opus, phir audio/webm;codecs=opus (Chrome),
// phir audio/mp4 (Safari, file voice-note.m4a) — maujooda media
// raaste se, type=audio ke saath.
//
// WhatsApp ka voice note asal me ogg/opus hota hai (PTT flag ke
// saath). webm audio WhatsApp client aam taur par nahi chala
// paate, aur m4a voice note ke roop me pakka nahi hai — isliye
// webm/m4a voice note yahan ffmpeg se ogg/opus me badal kar jaata
// hai. ffmpeg na mile (ya badalna fail ho) to asal file PTT flag
// ke saath hi jaati hai — bhejna rukta nahi, par chalegi ya nahi
// ye client par hai. Isliye runtime image me ffmpeg hona chahiye
// (Dockerfile coordinator ka hissa hai).

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// voiceNoteIntent batata hai ye audio voice note hai ya aam audio
// file: ogg/webm mime hamesha voice note maana jaata hai
// (MediaRecorder wahi deta hai); mp4/m4a sirf tab jab file ka naam
// voice-note se shuru ho (dashboard waisa hi bhejta hai) — warna
// m4a gaana bhi voice note ban jayega.
func voiceNoteIntent(mimeType, fileName string) bool {
	m := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch m {
	case "audio/ogg", "audio/webm":
		return true
	case "audio/mp4", "audio/m4a", "audio/x-m4a":
		base := strings.ToLower(filepath.Base(fileName))
		return strings.HasPrefix(base, "voice-note")
	default:
		return false
	}
}

// prepareVoiceNote loadMedia ke baad chalta hai: voice note ho to
// VoiceNote flag, webm/m4a ho to ogg/opus me badlav, aur ogg ho to
// lambai (Seconds) — taaki WhatsApp par voice note sahi dikhe.
func prepareVoiceNote(ctx context.Context, msg *store.Message, media *engine.MediaInput) {
	if msg.MediaType != "audio" || len(media.Data) == 0 {
		return
	}
	if !voiceNoteIntent(media.MimeType, media.FileName) {
		return
	}
	media.VoiceNote = true
	m := strings.ToLower(strings.TrimSpace(strings.Split(media.MimeType, ";")[0]))
	if m != "audio/ogg" {
		if data, err := transcodeToOggOpus(ctx, media.Data); err != nil {
			// ffmpeg nahi hai ya badlav fail — asal file PTT ke
			// saath jaayegi. Log me saaf rahe ki kyun.
			log.Printf("session: voice note ogg/opus me nahi badla (message %s, mime %s): %v — asal file PTT ke saath jaayegi",
				msg.ID, media.MimeType, err)
		} else {
			media.Data = data
			media.MimeType = "audio/ogg; codecs=opus"
			m = "audio/ogg"
		}
	}
	if m == "audio/ogg" {
		media.Seconds = oggOpusSeconds(media.Data)
	}
}

// transcodeToOggOpus ffmpeg se audio ko ogg/opus (mono, 32k) me
// badalta hai — WhatsApp voice note ka asal roop. Data pipe se
// jaata-aata hai, asthayi file nahi banti.
func transcodeToOggOpus(ctx context.Context, data []byte) ([]byte, error) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path,
		"-hide_banner", "-loglevel", "error",
		"-i", "pipe:0",
		"-vn", "-ac", "1", "-ar", "48000",
		"-c:a", "libopus", "-b:a", "32k",
		"-f", "ogg", "pipe:1")
	cmd.Stdin = bytes.NewReader(data)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if out.Len() == 0 {
		return nil, errEmptyTranscode
	}
	return out.Bytes(), nil
}

var errEmptyTranscode = errors.New("ffmpeg se khali file aayi")

// oggOpusSeconds ogg/opus data ki lambai second me deta hai:
// aakhri Ogg page ke granule position se (opus me granule 48kHz
// sample ginata hai). Na mile to 0 — WhatsApp phir khud andaza
// lagayega, bhejna nahi rukega.
func oggOpusSeconds(data []byte) uint32 {
	// Aakhri "OggS" page dhoondho; granule uske 6 byte baad
	// int64 little-endian hai.
	idx := bytes.LastIndex(data, []byte("OggS"))
	if idx < 0 || idx+14 > len(data) {
		return 0
	}
	granule := int64(binary.LittleEndian.Uint64(data[idx+6 : idx+14]))
	if granule <= 0 {
		return 0
	}
	secs := granule / 48000
	if secs == 0 {
		secs = 1 // chhota note bhi 0:00 na dikhe
	}
	if secs > 3600 {
		return 0
	}
	return uint32(secs)
}
