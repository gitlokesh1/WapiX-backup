package api

// Virtual WhatsApp chat endpoints — chat suchi, ek chat ka
// itihaas, unread saaf karna aur media file dena.
//
// Suraksha baaki instance raaston jaisi hi hai: ownedInstance malik
// jaanchta hai (doosre ka instance 404), instance-scoped key sirf
// apne instance par chalti hai, aur view-as (sirf dekhne wala)
// session par POST /chats/read auth middleware me hi 403 khaata
// hai. Bhejna maujooda raaston se hi hota hai (messages/text,
// messages/media, messages/group) — bheja message chat me mirror
// bankar dikhta hai.

import (
	"context"
	"errors"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// chatMessageJSON message object ka contract roop hai.
func chatMessageJSON(m *store.ChatMessage) map[string]any {
	return map[string]any{
		"id":            m.ID,
		"direction":     m.Direction,
		"chat_jid":      m.ChatJID,
		"from":          m.FromJID,
		"to":            m.ToJID,
		"type":          m.Type,
		"text":          m.Text,
		"caption":       m.Caption,
		"file_name":     m.FileName,
		"mime_type":     m.MimeType,
		"has_media":     m.MediaPath != "",
		"status":        m.Status,
		"wa_message_id": m.WAMessageID,
		"created_at":    m.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// chatPhone chat JID se number nikaalta hai; group/LID par khaali.
func chatPhone(chatJID string) string {
	user, server, ok := strings.Cut(chatJID, "@")
	if !ok || server != "s.whatsapp.net" {
		return ""
	}
	return user
}

// listChats: GET /instances/{id}/chats?q=&limit=&offset=
func (s *server) listChats(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	limit, offset, ok := parseLimitOffset(w, r)
	if !ok {
		return
	}
	chats, err := s.deps.DB.ListChats(r.Context(), inst.ID,
		strings.TrimSpace(r.URL.Query().Get("q")), limit, offset)
	if err != nil {
		log.Printf("api: chat suchi fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "chat suchi nahi mil payi")
		return
	}
	s.fillGroupNames(r.Context(), inst, chats)
	out := make([]map[string]any, 0, len(chats))
	for i := range chats {
		c := &chats[i]
		var last any
		if c.LastMessage != nil {
			last = chatMessageJSON(c.LastMessage)
		}
		out = append(out, map[string]any{
			"chat_jid":     c.ChatJID,
			"phone":        chatPhone(c.ChatJID),
			"name":         c.Name,
			"is_group":     c.IsGroup,
			"unread":       c.Unread,
			"last_at":      c.LastAt.UTC().Format(time.RFC3339),
			"last_message": last,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"chats": out})
}

// fillGroupNames bina-naam wale group chat ka naam ListGroups se
// bharta hai (instance connected ho tabhi) aur DB me darj kar deta
// hai taaki agli baar seedha mile. Na mile to naam khaali rehta
// hai — panel number/JID dikhayega. Nakami suchi ko nahi rokti.
func (s *server) fillGroupNames(ctx context.Context, inst *store.Instance, chats []store.ChatSummary) {
	need := false
	for i := range chats {
		if chats[i].IsGroup && chats[i].Name == "" {
			need = true
			break
		}
	}
	if !need || inst.State != session.StateConnected || s.deps.Manager == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	groups, err := s.deps.Manager.ListGroups(ctx, inst.ID)
	if err != nil {
		log.Printf("api: group naam bharne ke liye suchi fail (instance %s): %v", inst.ID, err)
		return
	}
	names := make(map[string]string, len(groups))
	for _, g := range groups {
		if g.Name != "" {
			names[g.JID] = g.Name
		}
	}
	for i := range chats {
		if chats[i].IsGroup && chats[i].Name == "" {
			if name, ok := names[chats[i].ChatJID]; ok {
				chats[i].Name = name
				if err := s.deps.DB.UpsertChatName(ctx, inst.ID, chats[i].ChatJID, name, true); err != nil {
					log.Printf("api: group naam darj fail (instance %s): %v", inst.ID, err)
				}
			}
		}
	}
}

// chatMessages: GET /instances/{id}/chats/messages?chat_jid=&limit=&before_id=&after_id=
func (s *server) chatMessages(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	chatJID := strings.TrimSpace(q.Get("chat_jid"))
	if chatJID == "" {
		writeError(w, http.StatusBadRequest, "chat_jid zaroori hai")
		return
	}
	beforeID := strings.TrimSpace(q.Get("before_id"))
	afterID := strings.TrimSpace(q.Get("after_id"))
	if beforeID != "" && afterID != "" {
		writeError(w, http.StatusBadRequest, "before_id aur after_id ek saath nahi chal sakte")
		return
	}
	limit, _, ok := parseLimitOffset(w, r)
	if !ok {
		return
	}
	msgs, err := s.deps.DB.ListChatMessages(r.Context(), inst.ID, chatJID, limit, beforeID, afterID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusBadRequest, "before_id/after_id is chat ka message nahi hai")
		return
	}
	if err != nil {
		log.Printf("api: chat message fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "chat message nahi mil paye")
		return
	}
	out := make([]map[string]any, 0, len(msgs))
	for i := range msgs {
		out = append(out, chatMessageJSON(&msgs[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

// markChatRead: POST /instances/{id}/chats/read {chat_jid}
func (s *server) markChatRead(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	var body struct {
		ChatJID string `json:"chat_jid"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	chatJID := strings.TrimSpace(body.ChatJID)
	if chatJID == "" {
		writeError(w, http.StatusBadRequest, "chat_jid zaroori hai")
		return
	}
	if err := s.deps.DB.MarkChatRead(r.Context(), inst.ID, chatJID); err != nil {
		log.Printf("api: chat padha darj fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "chat padha darj nahi ho paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// chatMedia: GET /instances/{id}/chats/media/{messageId}
// Media file ke bytes deta hai — sahi Content-Type ke saath,
// document par attachment. Sirf usi instance ka message chalega;
// media na ho to 404.
func (s *server) chatMedia(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	msg, err := s.deps.DB.GetChatMessage(r.Context(), inst.ID, r.PathValue("messageId"))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: chat media message padhna fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "media nahi mil paya")
		return
	}
	if err != nil || msg == nil || msg.MediaPath == "" {
		writeError(w, http.StatusNotFound, "media nahi mila")
		return
	}
	full, ok := chatMediaFilePath(s.deps.Manager.MediaDir(), msg.MediaPath)
	if !ok {
		// DB me raasta bigda hua hai — bahar ki file kabhi nahi
		// milegi, 404 hi imaandaar jawab hai.
		log.Printf("api: chat media raasta surakshit nahi hai (message %s)", msg.ID)
		writeError(w, http.StatusNotFound, "media nahi mila")
		return
	}
	f, err := os.Open(full)
	if err != nil {
		writeError(w, http.StatusNotFound, "media nahi mila")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		writeError(w, http.StatusNotFound, "media nahi mila")
		return
	}
	setChatMediaHeaders(w, msg, full)
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// inlineChatMediaTypes wo mime prakar hain jo chat me seedha
// (inline) dikh sakte hain. DB wala mime_type bharose ke layak
// nahi hai — aane wale WhatsApp message me bhejne wala, aur
// upload me grahak, use tay karta hai. text/html ya image/svg+xml
// jaisa prakar inline mile to dashboard ke origin par script chal
// sakti hai (stored XSS), isliye suchi se bahar ka har prakar
// application/octet-stream + attachment bankar jaata hai: file
// download ho jaayegi, browser use page ki tarah nahi kholega.
var inlineChatMediaTypes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true,
	"image/webp": true, "image/bmp": true, "image/avif": true,
	"video/mp4": true, "video/webm": true, "video/quicktime": true,
	"video/3gpp": true,
	"audio/ogg":  true, "audio/mpeg": true, "audio/mp4": true,
	"audio/aac": true, "audio/wav": true, "audio/x-wav": true,
	"audio/webm": true, "audio/opus": true, "audio/amr": true,
	"audio/3gpp":      true,
	"application/pdf": true,
}

// safeChatMediaType DB/extension wale mime ko jaanchkar asal me
// bheja jaane wala Content-Type aur inline chalega ya nahi, ye
// deta hai.
func safeChatMediaType(mimeType, fullPath string) (contentType string, inline bool) {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	if ct == "" {
		ct = strings.ToLower(strings.TrimSpace(
			strings.Split(mime.TypeByExtension(filepath.Ext(fullPath)), ";")[0]))
	}
	if inlineChatMediaTypes[ct] {
		return ct, true
	}
	return "application/octet-stream", false
}

// setChatMediaHeaders chat media ke suraksha header lagata hai:
//   - Content-Type sirf allowlist se (upar dekho),
//   - CSP sandbox: seedha khulne par bhi page script/origin se
//     band rahega (img/video tag me lagne par asar nahi),
//   - nosniff: browser prakar ka anumaan nahi lagayega,
//   - document aur allowlist-se-bahar file hamesha attachment.
func setChatMediaHeaders(w http.ResponseWriter, msg *store.ChatMessage, full string) {
	contentType, inline := safeChatMediaType(msg.MimeType, full)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if msg.Type == "document" || !inline {
		name := msg.FileName
		if name == "" {
			name = filepath.Base(full)
		}
		// Naam bhi bahar se aaya hai — header todne wale akshar
		// (quote, CR/LF, raasta) hata do.
		name = strings.Map(func(c rune) rune {
			if c == '"' || c == '\r' || c == '\n' || c == '/' || c == '\\' {
				return -1
			}
			return c
		}, filepath.Base(name))
		if name == "" || name == "." {
			name = "file"
		}
		disposition := mime.FormatMediaType("attachment",
			map[string]string{"filename": name})
		if disposition == "" {
			disposition = `attachment; filename="file"`
		}
		w.Header().Set("Content-Disposition", disposition)
	}
}

// chatMediaFilePath DB wale media_path ko asal file raaste me
// badalta hai, path traversal rok kar: raasta mediaDir/chat/ ke
// andar hi hona chahiye, warna ok=false.
func chatMediaFilePath(mediaDir, mediaPath string) (string, bool) {
	if mediaDir == "" || mediaPath == "" {
		return "", false
	}
	base := filepath.Clean(filepath.Join(mediaDir, "chat"))
	full := filepath.Clean(filepath.Join(mediaDir, filepath.FromSlash(mediaPath)))
	if full == base || !strings.HasPrefix(full, base+string(filepath.Separator)) {
		return "", false
	}
	return full, true
}
