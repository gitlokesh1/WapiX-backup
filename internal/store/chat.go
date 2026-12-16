package store

// Virtual WhatsApp chat ka itihaas (migration 0007).
//
// chat_messages me aane wale message (direction 'in') aur API se
// bheje gaye message ka mirror (direction 'out', queue_message_id se
// messages row se bandha) rehte hain. Mirror ka status queue ke
// status ke saath store.go ke Mark*/Claim/Requeue/Sweep me hi badalta
// hai — ek hi SQL statement me, taaki dono kabhi alag na hon.
// chats table chat ka naam rakhti hai (1-1 me push name, group me
// group ka naam); naam na mile to khaali.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ChatMessage chat itihaas ki ek row hai. Type contract wala prakar
// hai (text/image/video/document/audio/sticker/location/contact/
// reaction/unknown); Status aane wale par 'received', jaane wale par
// queue wala (queued/sending/sent/failed). MediaPath mediaDir ke
// saapeksh hai (chat/<file>); khaali ho to media file server par
// nahi hai.
type ChatMessage struct {
	ID             string
	Seq            int64
	InstanceID     string
	ChatJID        string
	Direction      string // in | out
	FromJID        string
	ToJID          string
	Type           string
	Text           string
	Caption        string
	FileName       string
	MimeType       string
	MediaPath      string
	Status         string
	WAMessageID    string
	PushName       string
	QueueMessageID *string
	ReadAt         *time.Time
	CreatedAt      time.Time
}

// ChatSummary chat suchi ki ek chat hai — naam, unread ginati aur
// aakhri message ke saath.
type ChatSummary struct {
	ChatJID     string
	Name        string
	IsGroup     bool
	Unread      int
	LastAt      time.Time
	LastMessage *ChatMessage
}

// ChatTypeOf kisi bhi message prakar ko contract wale prakar me
// badalta hai — anjaan prakar (poll, buttons_response, ...) 'unknown'
// ban jaata hai, uska text phir bhi bacha rehta hai.
func ChatTypeOf(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "text", "image", "video", "document", "audio", "sticker",
		"location", "contact", "reaction", "poll", "voice":
		return strings.ToLower(strings.TrimSpace(t))
	default:
		return "unknown"
	}
}

// ChatJIDFor queue ke to_phone se chat JID banata hai: group JID
// (…@g.us) jaisa hai waisa, number ho to number@s.whatsapp.net.
func ChatJIDFor(toPhone string) string {
	to := strings.TrimSpace(toPhone)
	if strings.Contains(to, "@") {
		return to
	}
	var b strings.Builder
	for _, r := range to {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return to
	}
	return b.String() + "@s.whatsapp.net"
}

// IsGroupJID batata hai chat JID group ka hai ya nahi.
func IsGroupJID(chatJID string) bool {
	return strings.HasSuffix(chatJID, "@g.us")
}

// isUUID batata hai string UUID roop me hai ya nahi — galat roop
// DB tak jaaye to PostgreSQL error deta hai; yahan pehle hi
// ErrNotFound ban jaata hai taaki API 400/404 de, 500 nahi.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// dbtx pool aur transaction dono ka saajha roop hai.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var chatColNames = []string{
	"id::text", "seq", "instance_id::text", "chat_jid", "direction",
	"from_jid", "to_jid", "type", "text", "caption", "file_name",
	"mime_type", "media_path", "status", "wa_message_id", "push_name",
	"queue_message_id::text", "read_at", "created_at",
}

// chatCols column suchi deta hai; prefix diya ho to har column usi
// alias se bandha aata hai (JOIN/CTE ke liye).
func chatCols(prefix string) string {
	if prefix == "" {
		return strings.Join(chatColNames, ", ")
	}
	out := make([]string, len(chatColNames))
	for i, c := range chatColNames {
		// "id::text" -> "l.id::text"
		name, cast, _ := strings.Cut(c, "::")
		out[i] = prefix + "." + name
		if cast != "" {
			out[i] += "::" + cast
		}
	}
	return strings.Join(out, ", ")
}

func scanChatMessage(row pgx.Row) (*ChatMessage, error) {
	var m ChatMessage
	err := row.Scan(&m.ID, &m.Seq, &m.InstanceID, &m.ChatJID, &m.Direction,
		&m.FromJID, &m.ToJID, &m.Type, &m.Text, &m.Caption, &m.FileName,
		&m.MimeType, &m.MediaPath, &m.Status, &m.WAMessageID, &m.PushName,
		&m.QueueMessageID, &m.ReadAt, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// insertChatMessageTx ek chat message likhta hai. Aane wala message
// wahi wa_message_id ke saath pehle se ho (dobara delivery) to nayi
// row nahi banti — purani row aur inserted=false milta hai.
func insertChatMessageTx(ctx context.Context, tx dbtx, msg *ChatMessage) (*ChatMessage, bool, error) {
	var createdAt *time.Time
	if !msg.CreatedAt.IsZero() {
		createdAt = &msg.CreatedAt
	}
	row := tx.QueryRow(ctx, `
		INSERT INTO chat_messages (instance_id, chat_jid, direction,
			from_jid, to_jid, type, text, caption, file_name, mime_type,
			media_path, status, wa_message_id, push_name,
			queue_message_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12,
			$13, $14, $15, COALESCE($16, now()))
		ON CONFLICT (instance_id, chat_jid, wa_message_id)
			WHERE direction = 'in' AND wa_message_id <> ''
			DO NOTHING
		RETURNING `+chatCols(""),
		msg.InstanceID, msg.ChatJID, msg.Direction, msg.FromJID, msg.ToJID,
		ChatTypeOf(msg.Type), msg.Text, msg.Caption, msg.FileName,
		msg.MimeType, msg.MediaPath, msg.Status, msg.WAMessageID,
		msg.PushName, msg.QueueMessageID, createdAt)
	saved, err := scanChatMessage(row)
	if errors.Is(err, ErrNotFound) {
		// Dobara delivery — purani row hi jawab hai.
		existing, ferr := scanChatMessage(tx.QueryRow(ctx, `
			SELECT `+chatCols("")+` FROM chat_messages
			WHERE instance_id = $1 AND chat_jid = $2
			  AND direction = 'in' AND wa_message_id = $3`,
			msg.InstanceID, msg.ChatJID, msg.WAMessageID))
		if ferr != nil {
			return nil, false, fmt.Errorf("store: chat message pehle se hai par mila nahi: %w", ferr)
		}
		return existing, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: chat message nahi likha gaya: %w", err)
	}
	return saved, true, nil
}

// upsertChatTx chat ka naam darj karta hai. Naam khaali diya ho to
// purana naam bacha rehta hai (group ka naam sender ke push name se
// kabhi nahi kuchla jaata — caller group par khaali hi deta hai).
func upsertChatTx(ctx context.Context, tx dbtx, instanceID, chatJID, name string, isGroup bool) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO chats (instance_id, chat_jid, name, is_group)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (instance_id, chat_jid) DO UPDATE SET
			name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name
			            ELSE chats.name END,
			is_group = chats.is_group OR EXCLUDED.is_group,
			updated_at = now()`,
		instanceID, chatJID, name, isGroup)
	if err != nil {
		return fmt.Errorf("store: chat naam darj nahi hua: %w", err)
	}
	return nil
}

// InsertChatMessage chat message aur chat ka naam ek transaction me
// likhta hai. chatName 1-1 chat me bhejne wale ka push name hai;
// group me khaali do (group ka naam alag se bharta hai). Dobara
// delivery par inserted=false aur purani row milti hai.
func (d *DB) InsertChatMessage(ctx context.Context, msg *ChatMessage, chatName string, isGroup bool) (*ChatMessage, bool, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("store: chat message transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)
	saved, inserted, err := insertChatMessageTx(ctx, tx, msg)
	if err != nil {
		return nil, false, err
	}
	if err := upsertChatTx(ctx, tx, msg.InstanceID, msg.ChatJID, chatName, isGroup); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, fmt.Errorf("store: chat message commit fail: %w", err)
	}
	return saved, inserted, nil
}

// UpsertChatName sirf chat ka naam darj/badalta hai (group naam
// ListGroups se bharne ke liye). Naam khaali ho to purana bacha
// rehta hai.
func (d *DB) UpsertChatName(ctx context.Context, instanceID, chatJID, name string, isGroup bool) error {
	return upsertChatTx(ctx, d.pool, instanceID, chatJID, name, isGroup)
}

// ListChats instance ki chat suchi deta hai — taaza chat pehle,
// unread ginati aur aakhri message ke saath. q naam ya number/JID
// par khojta hai (khaali ho to saari chat).
func (d *DB) ListChats(ctx context.Context, instanceID, q string, limit, offset int) ([]ChatSummary, error) {
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	// ILIKE ke khaas akshar khoj me aam akshar hi rahein.
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(q))
	// Suchi chats table se chalti hai aur har chat ka aakhri
	// message LATERAL se sirf ek row uthata hai
	// (chat_messages_chat_idx par seek + LIMIT 1). Pehle ye
	// DISTINCT ON se instance ka poora chat itihaas padhta tha —
	// itihaas badhne par suchi utni hi dheemi hoti jaati. Har
	// chat_messages wali chat ka chats record pakka hai: har
	// insert (InsertChatMessage, Enqueue ka mirror) usi
	// transaction me chats upsert karta hai, aur migration 0008
	// purane data ki reh gayi chat bhar deti hai. JOIN LATERAL
	// (LEFT nahi) isliye hai ki sirf naam wali chat (message
	// abhi ek bhi nahi) suchi me na aaye — purana vyavhaar yahi
	// tha. Unread ginati partial index se sirf bina-padhi row
	// padhti hai.
	rows, err := d.pool.Query(ctx, `
		WITH unread AS (
			SELECT chat_jid, count(*)::int AS n
			FROM chat_messages
			WHERE instance_id = $1 AND direction = 'in' AND read_at IS NULL
			GROUP BY chat_jid
		)
		SELECT `+chatCols("l")+`,
			c.name,
			c.is_group OR c.chat_jid LIKE '%@g.us',
			COALESCE(u.n, 0)
		FROM chats c
		JOIN LATERAL (
			SELECT `+chatCols("")+`
			FROM chat_messages
			WHERE instance_id = c.instance_id AND chat_jid = c.chat_jid
			ORDER BY seq DESC
			LIMIT 1
		) l ON true
		LEFT JOIN unread u ON u.chat_jid = c.chat_jid
		WHERE c.instance_id = $1
		  AND ($2 = ''
		   OR c.name ILIKE '%' || $2 || '%' ESCAPE '\'
		   OR c.chat_jid ILIKE '%' || $2 || '%' ESCAPE '\')
		ORDER BY l.seq DESC
		LIMIT $3 OFFSET $4`, instanceID, esc, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("store: chat suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []ChatSummary{}
	for rows.Next() {
		var last ChatMessage
		var sum ChatSummary
		err := rows.Scan(&last.ID, &last.Seq, &last.InstanceID, &last.ChatJID,
			&last.Direction, &last.FromJID, &last.ToJID, &last.Type,
			&last.Text, &last.Caption, &last.FileName, &last.MimeType,
			&last.MediaPath, &last.Status, &last.WAMessageID, &last.PushName,
			&last.QueueMessageID, &last.ReadAt, &last.CreatedAt,
			&sum.Name, &sum.IsGroup, &sum.Unread)
		if err != nil {
			return nil, fmt.Errorf("store: chat suchi padh nahi paye: %w", err)
		}
		sum.ChatJID = last.ChatJID
		sum.LastAt = last.CreatedAt
		msg := last
		sum.LastMessage = &msg
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: chat suchi adhuri: %w", err)
	}
	return out, nil
}

// ListChatMessages ek chat ke message purane se naye kram me deta
// hai. Dono cursor khaali hon to aakhri limit message; beforeID se
// usse purane page, afterID se uske baad ke naye (polling ke liye).
// Cursor is chat ka na ho to ErrNotFound.
func (d *DB) ListChatMessages(ctx context.Context, instanceID, chatJID string, limit int, beforeID, afterID string) ([]ChatMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	cursorSeq := func(id string) (int64, error) {
		if !isUUID(id) {
			return 0, ErrNotFound
		}
		var seq int64
		err := d.pool.QueryRow(ctx, `
			SELECT seq FROM chat_messages
			WHERE id = $1 AND instance_id = $2 AND chat_jid = $3`,
			id, instanceID, chatJID).Scan(&seq)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		if err != nil {
			return 0, fmt.Errorf("store: chat cursor nahi mila: %w", err)
		}
		return seq, nil
	}

	var query string
	var args []any
	reverse := false
	switch {
	case afterID != "":
		seq, err := cursorSeq(afterID)
		if err != nil {
			return nil, err
		}
		query = `SELECT ` + chatCols("") + ` FROM chat_messages
			WHERE instance_id = $1 AND chat_jid = $2 AND seq > $3
			ORDER BY seq ASC LIMIT $4`
		args = []any{instanceID, chatJID, seq, limit}
	case beforeID != "":
		seq, err := cursorSeq(beforeID)
		if err != nil {
			return nil, err
		}
		query = `SELECT ` + chatCols("") + ` FROM chat_messages
			WHERE instance_id = $1 AND chat_jid = $2 AND seq < $3
			ORDER BY seq DESC LIMIT $4`
		args = []any{instanceID, chatJID, seq, limit}
		reverse = true
	default:
		query = `SELECT ` + chatCols("") + ` FROM chat_messages
			WHERE instance_id = $1 AND chat_jid = $2
			ORDER BY seq DESC LIMIT $3`
		args = []any{instanceID, chatJID, limit}
		reverse = true
	}

	rows, err := d.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: chat message nahi mile: %w", err)
	}
	defer rows.Close()
	out := []ChatMessage{}
	for rows.Next() {
		m, err := scanChatMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("store: chat message padh nahi paye: %w", err)
		}
		out = append(out, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: chat message suchi adhuri: %w", err)
	}
	if reverse {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, nil
}

// MarkChatRead chat ke saare bina-padhe aane wale message padha
// hua darj karta hai (unread saaf). Chat ho hi na to bhi safalta
// hai — panel ke liye ye idempotent kaam hai.
func (d *DB) MarkChatRead(ctx context.Context, instanceID, chatJID string) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE chat_messages SET read_at = now()
		WHERE instance_id = $1 AND chat_jid = $2
		  AND direction = 'in' AND read_at IS NULL`,
		instanceID, chatJID)
	if err != nil {
		return fmt.Errorf("store: chat padha darj nahi hua: %w", err)
	}
	return nil
}

// GetChatMessage ek chat message deta hai, sirf usi instance ka —
// doosre instance ka message yahan nahi milega (ErrNotFound).
func (d *DB) GetChatMessage(ctx context.Context, instanceID, id string) (*ChatMessage, error) {
	if !isUUID(id) || !isUUID(instanceID) {
		return nil, ErrNotFound
	}
	m, err := scanChatMessage(d.pool.QueryRow(ctx, `
		SELECT `+chatCols("")+` FROM chat_messages
		WHERE id = $1 AND instance_id = $2`, id, instanceID))
	if err != nil {
		return nil, fmt.Errorf("store: chat message nahi mila: %w", err)
	}
	return m, nil
}

// SetChatMessageMedia download ho chuki media file ka raasta chat
// message par lagata hai. mime/file_name sirf tab bharte hain jab
// pehle se khaali hon.
func (d *DB) SetChatMessageMedia(ctx context.Context, id, mediaPath, mimeType, fileName string) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE chat_messages SET
			media_path = $2,
			mime_type = CASE WHEN mime_type = '' THEN $3 ELSE mime_type END,
			file_name = CASE WHEN file_name = '' THEN $4 ELSE file_name END
		WHERE id = $1`, id, mediaPath, mimeType, fileName)
	if err != nil {
		return fmt.Errorf("store: chat media raasta darj nahi hua: %w", err)
	}
	return nil
}

// SetChatMirrorMedia queue message ke mirror par media file ka
// raasta lagata hai — sirf tab jab mirror par pehle se koi file na
// ho (upload ki chat copy pehle se lagi ho to wahi rahegi).
func (d *DB) SetChatMirrorMedia(ctx context.Context, queueMessageID, mediaPath, mimeType, fileName string) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE chat_messages SET
			media_path = $2,
			mime_type = CASE WHEN mime_type = '' THEN $3 ELSE mime_type END,
			file_name = CASE WHEN file_name = '' THEN $4 ELSE file_name END
		WHERE queue_message_id = $1 AND media_path = ''`,
		queueMessageID, mediaPath, mimeType, fileName)
	if err != nil {
		return fmt.Errorf("store: chat mirror media darj nahi hua: %w", err)
	}
	return nil
}
