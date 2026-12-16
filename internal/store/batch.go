package store

// Batch (bulk) bhejna + opt-out suchi (migration 0013).
//
// Batch ek instance se kai numberon par text rotation ke saath
// bhejne ka kaam hai. Asal bhejna maujooda messages kataar se hi
// hota hai (internal/batch worker ek-ek recipient ko Enqueue
// karke uski asal sthiti ka intezaar karta hai) — ye parat sirf
// batch/recipient/optout ka record rakhti hai.
//
// Recipient status: pending / sending / sent / failed / skipped.
// skipped ka karan Error me machine code hai (opted_out /
// duplicate / invalid_phone / not_on_whatsapp / cancelled) —
// dashboard use apni bhasha me dikhayega. failed ka Error kataar
// wala fail karan hai, jaise GET /messages me dikhta hai.
//
// Opt-out customer ke hisaab se hai: ek number STOP bheje to
// customer ke kisi instance se use batch message nahi jayega.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// BatchQuietHours raat ke band samay ki setting hai: enabled ho
// to start_hour se end_hour tak (timezone ke hisaab se, aadhi
// raat paar bhi chalega jaise 22 -> 7) batch nahi bhejega.
type BatchQuietHours struct {
	Enabled   bool   `json:"enabled"`
	StartHour int    `json:"start_hour"`
	EndHour   int    `json:"end_hour"`
	Timezone  string `json:"timezone"`
}

// BatchMedia ek media ki setting hai. CaptionRotation true ho to
// caption messages template se baari-baari ghumega, warna pehla
// template har recipient ka caption hoga.
type BatchMedia struct {
	Type            string `json:"type"` // image | video | document
	URL             string `json:"url"`
	CaptionRotation bool   `json:"caption_rotation"`
}

// BatchSequenceStep sequence ka ek kadam hai: type text ho to
// Text, media ho to MediaURL (Text uska caption). GapSeconds is
// kadam se pehle ka intezaar hai (pehle kadam par nahi lagta).
type BatchSequenceStep struct {
	Type       string `json:"type"` // text | media
	Text       string `json:"text"`
	MediaURL   string `json:"media_url"`
	GapSeconds int    `json:"gap_seconds"`
}

// BatchPoll poll (kind=poll) ki setting hai.
type BatchPoll struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// BatchLocation location (kind=location) ki setting hai.
type BatchLocation struct {
	Lat     float64 `json:"lat"`
	Lng     float64 `json:"lng"`
	Name    string  `json:"name"`
	Address string  `json:"address"`
}

// BatchContact contact card (kind=contact) ki setting hai.
type BatchContact struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

// BatchStatusSetting status (kind=status) ki setting hai: type
// text/image/video; text ho to Text, media ho to MediaURL (Text
// caption). Status ek hi baar lagta hai, har recipient par nahi.
type BatchStatusSetting struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	MediaURL string `json:"media_url"`
}

// BatchRepeat repeat ki setting hai: every daily/weekly/monthly,
// time "HH:MM" (timezone me, khali timezone = UTC). Batch
// complete hote hi agla run scheduled ban jaata hai. Day monthly
// repeat ka anchor din hai (1–31; khali ho to mool batch ke din
// se pakda jaata hai, taaki Jan 31 -> Feb 28 ke baad Mar 28 na
// ho jaye, Mar 31 hi rahe).
type BatchRepeat struct {
	Every    string `json:"every"`
	Time     string `json:"time"`
	Timezone string `json:"timezone,omitempty"`
	Day      int    `json:"day,omitempty"`
}

// BatchFollowup followup ki setting hai: recipient ko bhejne ke
// AfterDays[i] din baad Messages[i] jayega (messages kam hon to
// aakhri wala dobara chalega). Jawab aa jaye to baaki followup
// ruk jaate hain.
type BatchFollowup struct {
	AfterDays []int    `json:"after_days"`
	Messages  []string `json:"messages"`
}

// UnmarshalJSON after_days ko array [1,3] aur akela number 3
// dono roop me leta hai (dashboard akela number bhejta hai).
func (f *BatchFollowup) UnmarshalJSON(data []byte) error {
	type alias BatchFollowup
	var raw struct {
		alias
		AfterDays json.RawMessage `json:"after_days"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*f = BatchFollowup(raw.alias)
	f.AfterDays = nil
	if len(raw.AfterDays) == 0 || string(raw.AfterDays) == "null" {
		return nil
	}
	var arr []int
	if err := json.Unmarshal(raw.AfterDays, &arr); err == nil {
		f.AfterDays = arr
		return nil
	}
	var single int
	if err := json.Unmarshal(raw.AfterDays, &single); err != nil {
		return err
	}
	if single > 0 {
		f.AfterDays = []int{single}
	}
	return nil
}

// BatchSettings batch ki raftaar/aaram wali setting hai — API
// contract wale hi naam. Delivery-settings field (scheduled_at se aage)
// extra_settings JSONB me rehte hain; jawab me poori settings
// wapas jaati hai.
type BatchSettings struct {
	TypingSeconds   int  `json:"typing_seconds"`
	DelayMinSeconds int  `json:"delay_min_seconds"`
	DelayMaxSeconds int  `json:"delay_max_seconds"`
	BatchSize       int  `json:"batch_size"`
	RestSeconds     int  `json:"rest_seconds"`
	CheckNumbers    bool `json:"check_numbers"`
	Dedupe          bool `json:"dedupe"`

	// Delivery settings.
	ScheduledAt         string              `json:"scheduled_at"` // RFC3339, khali = turant
	QuietHours          BatchQuietHours     `json:"quiet_hours"`
	HourlyLimit         int                 `json:"hourly_limit"` // 0 = seema nahi, instance-wise
	DailyLimit          int                 `json:"daily_limit"`
	Preset              string              `json:"preset"` // safe | normal | fast | ""
	InstanceIDs         []string            `json:"instance_ids"`
	Media               BatchMedia          `json:"media"`
	MediaURLs           []string            `json:"media_urls"`
	Links               []string            `json:"links"` // {{link}} rotation
	Sequence            []BatchSequenceStep `json:"sequence"`
	AutoDeleteSeconds   int                 `json:"auto_delete_seconds"` // 0 = band
	RetryCount          int                 `json:"retry_count"`
	RetryDelaySeconds   int                 `json:"retry_delay_seconds"`
	AutoStopFailPercent float64             `json:"auto_stop_fail_percent"` // 0 = band
	AutoStopMinSent     int                 `json:"auto_stop_min_sent"`

	// Message settings.
	Kind                string             `json:"kind"` // text|poll|voice|location|contact|sticker|status (khali=text)
	Poll                BatchPoll          `json:"poll"`
	VoiceURL            string             `json:"voice_url"`
	Location            BatchLocation      `json:"location"`
	Contact             BatchContact       `json:"contact"`
	StickerURL          string             `json:"sticker_url"`
	Status              BatchStatusSetting `json:"status"`
	GroupMentions       bool               `json:"group_mentions"`
	LanguageMessages    map[string]string  `json:"language_messages"`
	NameImage           bool               `json:"name_image"`
	LinkPreview         bool               `json:"link_preview"`
	SegmentLabel        string             `json:"segment_label"`
	Repeat              BatchRepeat        `json:"repeat"`
	Followup            BatchFollowup      `json:"followup"`
	ABTest              bool               `json:"ab_test"`
	PresetName          string             `json:"preset_name"`
	RecipientLimitDays  int                `json:"recipient_limit_days"`
	RecipientLimitCount int                `json:"recipient_limit_count"`
	RequireApproval     bool               `json:"require_approval"`
}

// batchExtraSettings extra_settings JSONB ka aakar hai — delivery
// settings wale hi field, taaki base column do jagah na likhe jayein.
type batchExtraSettings struct {
	QuietHours          BatchQuietHours     `json:"quiet_hours"`
	HourlyLimit         int                 `json:"hourly_limit"`
	DailyLimit          int                 `json:"daily_limit"`
	Preset              string              `json:"preset"`
	InstanceIDs         []string            `json:"instance_ids"`
	Media               BatchMedia          `json:"media"`
	MediaURLs           []string            `json:"media_urls"`
	Links               []string            `json:"links"`
	Sequence            []BatchSequenceStep `json:"sequence"`
	AutoDeleteSeconds   int                 `json:"auto_delete_seconds"`
	RetryCount          int                 `json:"retry_count"`
	RetryDelaySeconds   int                 `json:"retry_delay_seconds"`
	AutoStopFailPercent float64             `json:"auto_stop_fail_percent"`
	AutoStopMinSent     int                 `json:"auto_stop_min_sent"`
	Kind                string              `json:"kind"`
	Poll                BatchPoll           `json:"poll"`
	VoiceURL            string              `json:"voice_url"`
	Location            BatchLocation       `json:"location"`
	Contact             BatchContact        `json:"contact"`
	StickerURL          string              `json:"sticker_url"`
	Status              BatchStatusSetting  `json:"status"`
	GroupMentions       bool                `json:"group_mentions"`
	LanguageMessages    map[string]string   `json:"language_messages"`
	NameImage           bool                `json:"name_image"`
	LinkPreview         bool                `json:"link_preview"`
	SegmentLabel        string              `json:"segment_label"`
	Repeat              BatchRepeat         `json:"repeat"`
	Followup            BatchFollowup       `json:"followup"`
	ABTest              bool                `json:"ab_test"`
	PresetName          string              `json:"preset_name"`
	RecipientLimitDays  int                 `json:"recipient_limit_days"`
	RecipientLimitCount int                 `json:"recipient_limit_count"`
	RequireApproval     bool                `json:"require_approval"`
}

func (s BatchSettings) extra() batchExtraSettings {
	return batchExtraSettings{
		QuietHours: s.QuietHours, HourlyLimit: s.HourlyLimit,
		DailyLimit: s.DailyLimit, Preset: s.Preset,
		InstanceIDs: s.InstanceIDs, Media: s.Media,
		MediaURLs: s.MediaURLs, Links: s.Links, Sequence: s.Sequence,
		AutoDeleteSeconds: s.AutoDeleteSeconds, RetryCount: s.RetryCount,
		RetryDelaySeconds:   s.RetryDelaySeconds,
		AutoStopFailPercent: s.AutoStopFailPercent,
		AutoStopMinSent:     s.AutoStopMinSent,
		Kind:                s.Kind, Poll: s.Poll, VoiceURL: s.VoiceURL,
		Location: s.Location, Contact: s.Contact, StickerURL: s.StickerURL,
		Status: s.Status, GroupMentions: s.GroupMentions,
		LanguageMessages: s.LanguageMessages, NameImage: s.NameImage,
		LinkPreview: s.LinkPreview, SegmentLabel: s.SegmentLabel,
		Repeat: s.Repeat, Followup: s.Followup, ABTest: s.ABTest,
		PresetName: s.PresetName, RecipientLimitDays: s.RecipientLimitDays,
		RecipientLimitCount: s.RecipientLimitCount,
		RequireApproval:     s.RequireApproval,
	}
}

func (s *BatchSettings) applyExtra(e batchExtraSettings) {
	s.QuietHours, s.HourlyLimit, s.DailyLimit = e.QuietHours, e.HourlyLimit, e.DailyLimit
	s.Preset, s.InstanceIDs, s.Media = e.Preset, e.InstanceIDs, e.Media
	s.MediaURLs, s.Links, s.Sequence = e.MediaURLs, e.Links, e.Sequence
	s.AutoDeleteSeconds, s.RetryCount = e.AutoDeleteSeconds, e.RetryCount
	s.RetryDelaySeconds = e.RetryDelaySeconds
	s.AutoStopFailPercent, s.AutoStopMinSent = e.AutoStopFailPercent, e.AutoStopMinSent
	s.Kind, s.Poll, s.VoiceURL = e.Kind, e.Poll, e.VoiceURL
	s.Location, s.Contact, s.StickerURL = e.Location, e.Contact, e.StickerURL
	s.Status, s.GroupMentions = e.Status, e.GroupMentions
	s.LanguageMessages, s.NameImage = e.LanguageMessages, e.NameImage
	s.LinkPreview, s.SegmentLabel = e.LinkPreview, e.SegmentLabel
	s.Repeat, s.Followup, s.ABTest = e.Repeat, e.Followup, e.ABTest
	s.PresetName = e.PresetName
	s.RecipientLimitDays, s.RecipientLimitCount = e.RecipientLimitDays, e.RecipientLimitCount
	s.RequireApproval = e.RequireApproval
}

// NormalizeBatchSettings khali suchiyon ko [] banata hai (jawab
// me null na aaye) aur instance_ids khali ho to pehla instance
// bhar deta hai.
func NormalizeBatchSettings(s *BatchSettings, instanceID string) {
	if s.InstanceIDs == nil {
		s.InstanceIDs = []string{}
	}
	if len(s.InstanceIDs) == 0 && instanceID != "" {
		s.InstanceIDs = []string{instanceID}
	}
	if s.MediaURLs == nil {
		s.MediaURLs = []string{}
	}
	if s.Links == nil {
		s.Links = []string{}
	}
	if s.Sequence == nil {
		s.Sequence = []BatchSequenceStep{}
	}
	if s.Kind == "" {
		s.Kind = "text"
	}
	if s.Poll.Options == nil {
		s.Poll.Options = []string{}
	}
	if s.LanguageMessages == nil {
		s.LanguageMessages = map[string]string{}
	}
	// Dashboard teeno bhasha ki chaabi bhejta hai, khali wali bhi
	// ({en:"",hi:"",zh:""}) — khali matlab "wo bhasha nahi hai",
	// galti nahi. Yahan hata do taaki jaanch/persist/jawab teeno
	// me sirf bhari bhasha rahe.
	for lang, text := range s.LanguageMessages {
		if strings.TrimSpace(text) == "" {
			delete(s.LanguageMessages, lang)
		}
	}
	// Poll option ke aage-peeche ki khali jagah engine bhej-te
	// samay kaat deta hai; vote ka hash kata hue option par
	// banta hai — yahin kaat do taaki settings, bheja option aur
	// vote ginati teeno ek jaise rahein.
	s.Poll.Question = strings.TrimSpace(s.Poll.Question)
	for i := range s.Poll.Options {
		s.Poll.Options[i] = strings.TrimSpace(s.Poll.Options[i])
	}
	if s.Followup.AfterDays == nil {
		s.Followup.AfterDays = []int{}
	}
	if s.Followup.Messages == nil {
		s.Followup.Messages = []string{}
	}
}

// Batch ek bulk kaam hai, live ginati ke saath. Pending me
// 'pending' + 'sending' dono hain (jo abhi gaya nahi, wo pending
// hai) — total = sent + failed + skipped + pending hamesha.
type Batch struct {
	ID         string
	CustomerID string
	InstanceID string
	Name       string
	Status     string // running | paused | completed | cancelled | scheduled | stopped
	Messages   []string
	Settings   BatchSettings
	// Rotation ke saare instance (pehla InstanceID hi
	// hai), schedule ka samay, auto-stop ka karan, aur abhi rukne
	// ka karan (quiet_hours/hourly_limit/daily_limit, khali =
	// ruka nahi).
	InstanceIDs     []string
	ScheduledAt     *time.Time
	StopReason      string
	WaitReason      string
	ParentBatchID   string // repeat/copy ka mool batch, khali = mool hi hai
	EstimateSeconds int
	Total           int
	Sent            int
	Failed          int
	Skipped         int
	Pending         int
	CreatedAt       time.Time
	UpdatedAt       time.Time
	CompletedAt     *time.Time
}

// BatchRecipient batch ka ek paane wala hai. Vars template ke
// {{column}} bharne ke liye hain. RenderedText claim ke samay ka
// asal text hai; QueueMessageID kataar wali row ki pehchan.
type BatchRecipient struct {
	ID             string
	BatchID        string
	Phone          string
	Name           string
	Vars           map[string]any
	Status         string // pending | sending | sent | failed | skipped
	Error          string
	RenderedText   string
	QueueMessageID *string
	SentAt         *time.Time
	CreatedAt      time.Time
	// Rotation se mila instance, retry ginati, agli
	// koshish ka samay, sequence ka chal raha kadam, aur rotation
	// se chuna media (retry par wahi jayega).
	InstanceID    string
	Attempts      int
	NextAttemptAt *time.Time
	SeqStep       int
	MediaURL      string
	MediaType     string
	// A/B variant (A/B, khali = A/B test nahi) aur jawab
	// aane ka samay (followup rukne ka saboot).
	Variant   string
	RepliedAt *time.Time
}

// BatchAutoDelete bheje message ko samay par delete-for-everyone
// (revoke) karne ka record hai (migration 0014).
type BatchAutoDelete struct {
	ID          string
	BatchID     string
	InstanceID  string
	Phone       string
	WAMessageID string
	DeleteAt    time.Time
	Attempts    int
}

// Optout opt-out suchi ki ek row hai. Source: manual | stop.
type Optout struct {
	Phone     string
	Source    string
	CreatedAt time.Time
}

// NormalizePhone number ko sirf ankon me badalta hai (desh-code
// samet): aage ka '+', khali jagah, '-' aur koshthak hat jaate
// hain. Sahi ho (7–15 ank) to (ank, true), warna ("", false).
func NormalizePhone(s string) (string, bool) {
	var b strings.Builder
	for _, c := range strings.TrimSpace(s) {
		switch {
		case c >= '0' && c <= '9':
			b.WriteRune(c)
		case c == '+' || c == ' ' || c == '-' || c == '(' || c == ')' || c == '.':
			// sajawat hai, chhod do
		default:
			return "", false
		}
	}
	digits := b.String()
	if len(digits) < 7 || len(digits) > 15 {
		return "", false
	}
	return digits, true
}

// IsStopMessage batata hai ki aane wala message akela shabd
// "STOP" hai ya nahi (chhota-bada akshar, aage-peeche khali jagah
// chalegi; "STOP please" ya "please stop" nahi chalega).
func IsStopMessage(text string) bool {
	return strings.EqualFold(strings.TrimSpace(text), "stop")
}

// PhoneFromJID user JID (number@s.whatsapp.net, device wala roop
// bhi) se number nikaalta hai. Group/LID/status JID par ("",
// false) — LID ke ank asal number nahi hote, unpar opt-out
// lagana galat hoga.
func PhoneFromJID(jid string) (string, bool) {
	user, server, ok := strings.Cut(strings.TrimSpace(jid), "@")
	if !ok || server != "s.whatsapp.net" {
		return "", false
	}
	if i := strings.Index(user, ":"); i >= 0 {
		user = user[:i]
	}
	return NormalizePhone(user)
}

const batchCols = `b.id::text, b.customer_id::text, b.instance_id::text,
	b.name, b.status, b.messages, b.typing_seconds, b.delay_min_seconds,
	b.delay_max_seconds, b.batch_size, b.rest_seconds, b.check_numbers,
	b.dedupe, b.estimate_seconds, b.created_at, b.updated_at, b.completed_at,
	b.scheduled_at, b.stop_reason, b.wait_reason, b.extra_settings,
	COALESCE(b.parent_batch_id::text, ''),
	COALESCE(c.total, 0), COALESCE(c.sent, 0), COALESCE(c.failed, 0),
	COALESCE(c.skipped, 0), COALESCE(c.pending, 0)`

const batchCountsJoin = `
	LEFT JOIN (
		SELECT batch_id,
			count(*) AS total,
			count(*) FILTER (WHERE status = 'sent') AS sent,
			count(*) FILTER (WHERE status = 'failed') AS failed,
			count(*) FILTER (WHERE status = 'skipped') AS skipped,
			count(*) FILTER (WHERE status IN ('pending', 'sending')) AS pending
		FROM batch_recipients GROUP BY batch_id
	) c ON c.batch_id = b.id`

func scanBatch(row pgx.Row) (*Batch, error) {
	var bt Batch
	var messagesJSON, extraJSON []byte
	err := row.Scan(&bt.ID, &bt.CustomerID, &bt.InstanceID, &bt.Name,
		&bt.Status, &messagesJSON, &bt.Settings.TypingSeconds,
		&bt.Settings.DelayMinSeconds, &bt.Settings.DelayMaxSeconds,
		&bt.Settings.BatchSize, &bt.Settings.RestSeconds,
		&bt.Settings.CheckNumbers, &bt.Settings.Dedupe,
		&bt.EstimateSeconds, &bt.CreatedAt, &bt.UpdatedAt, &bt.CompletedAt,
		&bt.ScheduledAt, &bt.StopReason, &bt.WaitReason, &extraJSON, &bt.ParentBatchID,
		&bt.Total, &bt.Sent, &bt.Failed, &bt.Skipped, &bt.Pending)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	bt.Messages = []string{}
	if len(messagesJSON) > 0 {
		if err := json.Unmarshal(messagesJSON, &bt.Messages); err != nil {
			return nil, fmt.Errorf("store: batch messages padhna fail: %w", err)
		}
	}
	if len(extraJSON) > 0 {
		var extra batchExtraSettings
		if err := json.Unmarshal(extraJSON, &extra); err != nil {
			return nil, fmt.Errorf("store: batch settings padhna fail: %w", err)
		}
		bt.Settings.applyExtra(extra)
	}
	if bt.ScheduledAt != nil {
		bt.Settings.ScheduledAt = bt.ScheduledAt.Format(time.RFC3339)
	}
	NormalizeBatchSettings(&bt.Settings, bt.InstanceID)
	bt.InstanceIDs = bt.Settings.InstanceIDs
	return &bt, nil
}

// CreateBatch batch aur uske saare recipient ek transaction me
// banata hai. Recipient ki shuruati sthiti caller tay karke deta
// hai (pending, ya dedupe/opt-out/galat number par skipped karan
// ke saath). Pending ek bhi na ho to batch seedha 'completed'
// banta hai — worker ko khali kaam nahi milega.
func (d *DB) CreateBatch(ctx context.Context, bt *Batch, recipients []BatchRecipient) (*Batch, error) {
	messagesJSON, err := json.Marshal(bt.Messages)
	if err != nil {
		return nil, fmt.Errorf("store: batch messages likhna fail: %w", err)
	}
	pending := 0
	for _, r := range recipients {
		if r.Status == "pending" || r.Status == "" {
			pending++
		}
	}
	// Schedule bhavishya me ho to batch 'scheduled' banta hai —
	// samay se pehle worker use nahi uthayega.
	scheduledAt := bt.ScheduledAt
	if scheduledAt == nil && bt.Settings.ScheduledAt != "" {
		if t, err := time.Parse(time.RFC3339, bt.Settings.ScheduledAt); err == nil {
			scheduledAt = &t
		}
	}
	NormalizeBatchSettings(&bt.Settings, bt.InstanceID)
	extraJSON, err := json.Marshal(bt.Settings.extra())
	if err != nil {
		return nil, fmt.Errorf("store: batch settings likhna fail: %w", err)
	}
	status := "running"
	if pending == 0 {
		status = "completed"
	} else if bt.Settings.RequireApproval {
		// Approve se pehle worker nahi uthayega (runnable suchi
		// me awaiting_approval nahi aata).
		status = "awaiting_approval"
	} else if scheduledAt != nil && scheduledAt.After(time.Now()) {
		status = "scheduled"
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: batch transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO batches (customer_id, instance_id, name, status, messages,
			typing_seconds, delay_min_seconds, delay_max_seconds,
			batch_size, rest_seconds, check_numbers, dedupe,
			estimate_seconds, completed_at, scheduled_at, extra_settings,
			parent_batch_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13,
			CASE WHEN $4 = 'completed' THEN now() END, $14, $15,
			NULLIF($16, '')::uuid)
		RETURNING id::text`,
		bt.CustomerID, bt.InstanceID, bt.Name, status, messagesJSON,
		bt.Settings.TypingSeconds, bt.Settings.DelayMinSeconds,
		bt.Settings.DelayMaxSeconds, bt.Settings.BatchSize,
		bt.Settings.RestSeconds, bt.Settings.CheckNumbers,
		bt.Settings.Dedupe, bt.EstimateSeconds, scheduledAt, extraJSON, bt.ParentBatchID).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("store: batch nahi bana: %w", err)
	}
	for _, r := range recipients {
		varsJSON, err := json.Marshal(r.Vars)
		if err != nil {
			return nil, fmt.Errorf("store: recipient vars likhna fail: %w", err)
		}
		if r.Vars == nil {
			varsJSON = []byte("{}")
		}
		rStatus := r.Status
		if rStatus == "" {
			rStatus = "pending"
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO batch_recipients (batch_id, phone, name, vars, status, error)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			id, r.Phone, r.Name, varsJSON, rStatus, r.Error); err != nil {
			return nil, fmt.Errorf("store: batch recipient nahi bana: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO batch_audit (batch_id, customer_id, action, detail)
		VALUES ($1, $2, 'created', $3)`,
		id, bt.CustomerID, auditDetailJSON(map[string]any{
			"status": status, "recipients": len(recipients),
			"parent_batch_id": bt.ParentBatchID,
		})); err != nil {
		return nil, fmt.Errorf("store: batch audit nahi bana: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("store: batch commit fail: %w", err)
	}
	return d.GetBatch(ctx, id)
}

// GetBatch ek batch live ginati ke saath deta hai; na ho to
// ErrNotFound. Malik ki jaanch caller ki hai (API parat
// GetBatchForCustomer use karti hai).
func (d *DB) GetBatch(ctx context.Context, id string) (*Batch, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	bt, err := scanBatch(d.pool.QueryRow(ctx,
		`SELECT `+batchCols+` FROM batches b `+batchCountsJoin+` WHERE b.id = $1`, id))
	if err != nil {
		return nil, fmt.Errorf("store: batch nahi mila: %w", err)
	}
	return bt, nil
}

// GetBatchForCustomer customer ka apna batch deta hai — doosre
// ka batch ErrNotFound dikhega, jaise hai hi nahi.
func (d *DB) GetBatchForCustomer(ctx context.Context, customerID, id string) (*Batch, error) {
	if !isUUID(id) || !isUUID(customerID) {
		return nil, ErrNotFound
	}
	bt, err := scanBatch(d.pool.QueryRow(ctx,
		`SELECT `+batchCols+` FROM batches b `+batchCountsJoin+
			` WHERE b.id = $1 AND b.customer_id = $2`, id, customerID))
	if err != nil {
		return nil, fmt.Errorf("store: batch nahi mila: %w", err)
	}
	return bt, nil
}

// ListBatchesForCustomer customer ke batch naye pehle deta hai.
// instanceID khali na ho to sirf us instance ke (instance-scoped
// key ke liye).
func (d *DB) ListBatchesForCustomer(ctx context.Context, customerID, instanceID string) ([]Batch, error) {
	if !isUUID(customerID) {
		return nil, ErrNotFound
	}
	query := `SELECT ` + batchCols + ` FROM batches b ` + batchCountsJoin +
		` WHERE b.customer_id = $1`
	args := []any{customerID}
	if instanceID != "" {
		if !isUUID(instanceID) {
			return []Batch{}, nil
		}
		query += ` AND (b.instance_id = $2 OR b.extra_settings -> 'instance_ids' @> jsonb_build_array($2::text))`
		args = append(args, instanceID)
	}
	query += ` ORDER BY b.created_at DESC, b.id DESC LIMIT 200`
	rows, err := d.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: batch suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []Batch{}
	for rows.Next() {
		bt, err := scanBatch(rows)
		if err != nil {
			return nil, fmt.Errorf("store: batch padh nahi paye: %w", err)
		}
		out = append(out, *bt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: batch suchi adhuri: %w", err)
	}
	return out, nil
}

// ListRunnableBatches chal rahe (running) aur samay aa gaya
// scheduled batch deta hai — batch worker har chakkar me yahi
// poochta hai. Restart ke baad bhi running/scheduled batch yahin
// se aage badhta hai; samay se pehle scheduled nahi milega.
func (d *DB) ListRunnableBatches(ctx context.Context) ([]Batch, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT `+batchCols+` FROM batches b `+batchCountsJoin+
			` WHERE b.status = 'running' OR (b.status = 'scheduled' AND (b.scheduled_at IS NULL OR b.scheduled_at <= now())) ORDER BY b.created_at ASC, b.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: running batch suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []Batch{}
	for rows.Next() {
		bt, err := scanBatch(rows)
		if err != nil {
			return nil, fmt.Errorf("store: batch padh nahi paye: %w", err)
		}
		out = append(out, *bt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: running batch suchi adhuri: %w", err)
	}
	return out, nil
}

const recipientCols = `id::text, batch_id::text, phone, name, vars, status,
	error, rendered_text, queue_message_id::text, sent_at, created_at,
	COALESCE(instance_id::text, ''), attempts, next_attempt_at, seq_step,
	media_url, media_type, variant, replied_at`

func scanRecipient(row pgx.Row) (*BatchRecipient, error) {
	var r BatchRecipient
	var varsJSON []byte
	err := row.Scan(&r.ID, &r.BatchID, &r.Phone, &r.Name, &varsJSON,
		&r.Status, &r.Error, &r.RenderedText, &r.QueueMessageID,
		&r.SentAt, &r.CreatedAt, &r.InstanceID, &r.Attempts,
		&r.NextAttemptAt, &r.SeqStep, &r.MediaURL, &r.MediaType, &r.Variant, &r.RepliedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Vars = map[string]any{}
	if len(varsJSON) > 0 {
		if err := json.Unmarshal(varsJSON, &r.Vars); err != nil {
			return nil, fmt.Errorf("store: recipient vars padhna fail: %w", err)
		}
	}
	return &r, nil
}

// ListBatchRecipients batch ki report deta hai, asal kram me.
func (d *DB) ListBatchRecipients(ctx context.Context, batchID string) ([]BatchRecipient, error) {
	if !isUUID(batchID) {
		return nil, ErrNotFound
	}
	rows, err := d.pool.Query(ctx,
		`SELECT `+recipientCols+` FROM batch_recipients
		 WHERE batch_id = $1 ORDER BY seq ASC`, batchID)
	if err != nil {
		return nil, fmt.Errorf("store: recipient report nahi mili: %w", err)
	}
	defer rows.Close()
	out := []BatchRecipient{}
	for rows.Next() {
		r, err := scanRecipient(rows)
		if err != nil {
			return nil, fmt.Errorf("store: recipient padh nahi paye: %w", err)
		}
		out = append(out, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: recipient report adhuri: %w", err)
	}
	return out, nil
}

// NextBatchRecipient agla kaam deta hai: pehle atka hua 'sending'
// (restart ke baad wahi recipient aage badhega, dobara nahi
// jayega), warna sabse purana 'pending'. attempted ab tak koshish
// hue (sent+failed) recipient ki ginati hai — rotation aur
// batch_size wala aaram isi se tay hota hai. Kaam na bacha ho to
// (nil, attempted, nil).
func (d *DB) NextBatchRecipient(ctx context.Context, batchID string) (*BatchRecipient, int, error) {
	var attempted int
	err := d.pool.QueryRow(ctx, `
		SELECT count(*) FROM batch_recipients
		WHERE batch_id = $1 AND status IN ('sent', 'failed')`, batchID).Scan(&attempted)
	if err != nil {
		return nil, 0, fmt.Errorf("store: batch koshish ginati nahi mili: %w", err)
	}
	r, err := scanRecipient(d.pool.QueryRow(ctx,
		`SELECT `+recipientCols+` FROM batch_recipients
		 WHERE batch_id = $1 AND (status = 'sending'
		   OR (status = 'pending'
		       AND (next_attempt_at IS NULL OR next_attempt_at <= now())))
		 ORDER BY (status = 'pending'), seq ASC LIMIT 1`, batchID))
	if errors.Is(err, ErrNotFound) {
		return nil, attempted, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("store: agla recipient nahi mila: %w", err)
	}
	return r, attempted, nil
}

// ClaimBatchRecipient pending recipient ko 'sending' karta hai,
// rendered text aur chune hue instance/media ke saath (rotation
// ka faisla yahin pakka hota hai — retry/restart par wahi
// rahega). CAS hai: sthiti pending na ho to (false, nil) — do
// worker ek hi recipient kabhi nahi uthayenge. instanceID khali
// ho to purana instance bacha rehta hai.
func (d *DB) ClaimBatchRecipient(ctx context.Context, id, renderedText, instanceID, mediaURL, mediaType string) (bool, error) {
	var inst any
	if instanceID != "" && isUUID(instanceID) {
		inst = instanceID
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients
		SET status = 'sending', rendered_text = $2,
			instance_id = COALESCE($3, instance_id),
			media_url = $4, media_type = $5,
			next_attempt_at = NULL, updated_at = now()
		WHERE id = $1 AND status = 'pending'`,
		id, renderedText, inst, mediaURL, mediaType)
	if err != nil {
		return false, fmt.Errorf("store: recipient claim nahi hua: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// SetRecipientQueueMessage recipient ko kataar wali message row
// se jodta hai (enqueue ke turant baad).
func (d *DB) SetRecipientQueueMessage(ctx context.Context, id, messageID string) error {
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients SET queue_message_id = $2, updated_at = now()
		WHERE id = $1 AND status = 'sending'`, id, messageID)
	if err != nil {
		return fmt.Errorf("store: recipient kataar se nahi juda: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// FinishBatchRecipient recipient ki aakhri sthiti darj karta hai
// (sent / failed / skipped), karan aur bhejne ke samay ke saath.
// Sirf 'sending' wala hi finish hoga.
func (d *DB) FinishBatchRecipient(ctx context.Context, id, status, errText string, sentAt *time.Time) error {
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients
		SET status = $2, error = $3, sent_at = $4, updated_at = now()
		WHERE id = $1 AND status = 'sending'`, id, status, errText, sentAt)
	if err != nil {
		return fmt.Errorf("store: recipient sthiti darj nahi hui: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ResetBatchRecipient 'sending' recipient ko wapas 'pending'
// karta hai — pause typing ke beech aaya ho ya server band ho
// raha ho, message kataar me gaya hi nahi tha. Kataar se juda
// recipient reset nahi hoga (queue_message_id bhara ho to false)
// — wo message ja sakta hai, use pending karna duplicate bhejega.
func (d *DB) ResetBatchRecipient(ctx context.Context, id string) (bool, error) {
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients
		SET status = 'pending',
			rendered_text = CASE WHEN seq_step = 0 THEN '' ELSE rendered_text END,
			updated_at = now()
		WHERE id = $1 AND status = 'sending' AND queue_message_id IS NULL`, id)
	if err != nil {
		return false, fmt.Errorf("store: recipient wapas pending nahi hua: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// SkipPendingBatchRecipients batch ke saare pending recipient
// skipped karta hai diye karan ke saath (cancel par). 'sending'
// wala nahi chhoota — wo kataar me hai, uska nateeja worker
// darj karega. Kitne hue wo ginati lautti hai.
func (d *DB) SkipPendingBatchRecipients(ctx context.Context, batchID, errText string) (int64, error) {
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients
		SET status = 'skipped', error = $2, updated_at = now()
		WHERE batch_id = $1 AND status = 'pending'`, batchID, errText)
	if err != nil {
		return 0, fmt.Errorf("store: pending recipient skip nahi hue: %w", err)
	}
	return tag.RowsAffected(), nil
}

// SetBatchStatus batch ki sthiti CAS se badalta hai: maujooda
// sthiti from me se ek ho tabhi to lagegi. Badlav hua to true.
// cancelled/completed par completed_at bhi lagta hai.
func (d *DB) SetBatchStatus(ctx context.Context, id string, from []string, to string) (bool, error) {
	if !isUUID(id) {
		return false, nil
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE batches
		SET status = $3, updated_at = now(),
			completed_at = CASE WHEN $3 IN ('completed', 'cancelled', 'stopped')
				THEN now() ELSE completed_at END,
			stop_reason = CASE WHEN $3 IN ('running', 'scheduled')
				THEN '' ELSE stop_reason END,
			wait_reason = CASE WHEN $3 IN ('running', 'scheduled')
				THEN wait_reason ELSE '' END
		WHERE id = $1 AND status = ANY($2)`, id, from, to)
	if err != nil {
		return false, fmt.Errorf("store: batch sthiti nahi badli: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// CompleteBatchIfDone running batch ko completed karta hai jab
// koi pending/sending recipient na bacha ho. Hua to true.
func (d *DB) CompleteBatchIfDone(ctx context.Context, id string) (bool, error) {
	tag, err := d.pool.Exec(ctx, `
		UPDATE batches
		SET status = 'completed', completed_at = now(), updated_at = now(),
			wait_reason = ''
		WHERE id = $1 AND status IN ('running', 'scheduled')
		  AND NOT EXISTS (
			SELECT 1 FROM batch_recipients
			WHERE batch_id = $1 AND status IN ('pending', 'sending'))`, id)
	if err != nil {
		return false, fmt.Errorf("store: batch completed darj nahi hua: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// --- Auto-stop / wait / retry / sequence / seema / auto-delete ---

// StopBatch running batch ko auto-stop karta hai karan ke saath.
// Pending recipient pending hi rehte hain — resume par batch
// wahin se aage badh sakta hai.
func (d *DB) StopBatch(ctx context.Context, id, reason string) (bool, error) {
	if !isUUID(id) {
		return false, nil
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE batches
		SET status = 'stopped', stop_reason = $2, wait_reason = '',
			completed_at = now(), updated_at = now()
		WHERE id = $1 AND status = 'running'`, id, reason)
	if err != nil {
		return false, fmt.Errorf("store: batch auto-stop nahi hua: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// SetBatchWaitReason batch ke rukne ka karan darj karta hai
// (quiet_hours / hourly_limit / daily_limit; khali = ruka nahi).
// Sirf running/scheduled batch par lagega.
func (d *DB) SetBatchWaitReason(ctx context.Context, id, reason string) error {
	if !isUUID(id) {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		UPDATE batches SET wait_reason = $2, updated_at = now()
		WHERE id = $1 AND status IN ('running', 'scheduled')
		  AND wait_reason <> $2`, id, reason)
	if err != nil {
		return fmt.Errorf("store: batch wait karan darj nahi hua: %w", err)
	}
	return nil
}

// RequeueBatchRecipient fail hue recipient ko retry ke liye
// wapas pending karta hai: attempts badhta hai, agli koshish
// nextAttemptAt se pehle nahi hogi, rendered/instance/media/
// seq_step bache rehte hain taaki retry wahi message wahi number
// se bheje.
func (d *DB) RequeueBatchRecipient(ctx context.Context, id string, nextAttemptAt time.Time) (bool, error) {
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients
		SET status = 'pending', attempts = attempts + 1,
			next_attempt_at = $2, queue_message_id = NULL,
			error = '', updated_at = now()
		WHERE id = $1 AND status = 'sending'`, id, nextAttemptAt)
	if err != nil {
		return false, fmt.Errorf("store: recipient retry ke liye wapas nahi gaya: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// AdvanceRecipientSequence sequence ke agle kadam par le jaata
// hai: recipient 'sending' hi rehta hai, kataar jod hat jaata
// hai. Restart par yahi kadam aage badhega, peeche wale dobara
// nahi jayenge.
func (d *DB) AdvanceRecipientSequence(ctx context.Context, id string, nextStep int) error {
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients
		SET seq_step = $2, queue_message_id = NULL, updated_at = now()
		WHERE id = $1 AND status = 'sending'`, id, nextStep)
	if err != nil {
		return fmt.Errorf("store: sequence kadam aage nahi badha: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// InstanceSentSince instance se since ke baad bheje gaye message
// gin-ta hai (batch + aam, messages kataar se) aur sabse purane
// ka samay deta hai — ghanta/din seema ka hisaab isi se hota hai
// aur seema poori ho to purana message khidki se bahar hote hi
// jagah banti hai.
func (d *DB) InstanceSentSince(ctx context.Context, instanceID string, since time.Time) (int, *time.Time, error) {
	if !isUUID(instanceID) {
		return 0, nil, nil
	}
	var count int
	var oldest *time.Time
	err := d.pool.QueryRow(ctx, `
		SELECT count(*), min(sent_at) FROM messages
		WHERE instance_id = $1 AND status = 'sent' AND sent_at > $2`,
		instanceID, since).Scan(&count, &oldest)
	if err != nil {
		return 0, nil, fmt.Errorf("store: instance bheje message ginati nahi mili: %w", err)
	}
	return count, oldest, nil
}

// ScheduleBatchAutoDelete bheje message ka auto-delete record
// banata hai. WAMessageID khali ho to record nahi banta (delete
// karne ko pehchan hi nahi hai) — caller log karega.
func (d *DB) ScheduleBatchAutoDelete(ctx context.Context, ad *BatchAutoDelete) error {
	if ad.WAMessageID == "" || !isUUID(ad.BatchID) || !isUUID(ad.InstanceID) {
		return nil
	}
	// Ek message ka ek hi auto-delete record (migration 0016 ka
	// unique index) — restart par wahi sent message dobara dikhe
	// to doosra record nahi banega, warna delete ke baad doosra
	// revoke fail hokar jhoothi failed entry chhodta tha.
	_, err := d.pool.Exec(ctx, `
		INSERT INTO batch_auto_deletes
			(batch_id, instance_id, phone, wa_message_id, delete_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (batch_id, wa_message_id) DO NOTHING`,
		ad.BatchID, ad.InstanceID, ad.Phone, ad.WAMessageID, ad.DeleteAt)
	if err != nil {
		return fmt.Errorf("store: auto-delete record nahi bana: %w", err)
	}
	return nil
}

// DueBatchAutoDeletes samay aa gaye pending auto-delete deta hai.
func (d *DB) DueBatchAutoDeletes(ctx context.Context, limit int) ([]BatchAutoDelete, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.pool.Query(ctx, `
		SELECT id::text, batch_id::text, instance_id::text, phone,
			wa_message_id, delete_at, attempts
		FROM batch_auto_deletes
		WHERE status = 'pending' AND delete_at <= now()
		ORDER BY delete_at ASC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: due auto-delete nahi mile: %w", err)
	}
	defer rows.Close()
	out := []BatchAutoDelete{}
	for rows.Next() {
		var ad BatchAutoDelete
		if err := rows.Scan(&ad.ID, &ad.BatchID, &ad.InstanceID, &ad.Phone,
			&ad.WAMessageID, &ad.DeleteAt, &ad.Attempts); err != nil {
			return nil, fmt.Errorf("store: auto-delete padh nahi paye: %w", err)
		}
		out = append(out, ad)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: auto-delete suchi adhuri: %w", err)
	}
	return out, nil
}

// FinishBatchAutoDelete auto-delete ki aakhri sthiti darj karta
// hai (done / failed karan ke saath).
func (d *DB) FinishBatchAutoDelete(ctx context.Context, id, status, errText string) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE batch_auto_deletes
		SET status = $2, error = $3, updated_at = now()
		WHERE id = $1 AND status = 'pending'`, id, status, errText)
	if err != nil {
		return fmt.Errorf("store: auto-delete sthiti darj nahi hui: %w", err)
	}
	return nil
}

// RetryBatchAutoDelete fail hue auto-delete ko dobara koshish ke
// liye aage dhakelta hai.
func (d *DB) RetryBatchAutoDelete(ctx context.Context, id string, nextAt time.Time, errText string) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE batch_auto_deletes
		SET attempts = attempts + 1, delete_at = $2, error = $3,
			updated_at = now()
		WHERE id = $1 AND status = 'pending'`, id, nextAt, errText)
	if err != nil {
		return fmt.Errorf("store: auto-delete retry darj nahi hua: %w", err)
	}
	return nil
}

// --- Opt-out ---

// AddOptout number ko customer ki opt-out suchi me jodta hai.
// Pehle se ho to wahi purani row lautti hai aur created=false —
// source/created_at pehli baar wale hi rahenge.
func (d *DB) AddOptout(ctx context.Context, customerID, phone, source string) (*Optout, bool, error) {
	if !isUUID(customerID) {
		return nil, false, ErrNotFound
	}
	if source != "stop" {
		source = "manual"
	}
	var o Optout
	err := d.pool.QueryRow(ctx, `
		INSERT INTO optouts (customer_id, phone, source)
		VALUES ($1, $2, $3)
		ON CONFLICT (customer_id, phone) DO NOTHING
		RETURNING phone, source, created_at`,
		customerID, phone, source).Scan(&o.Phone, &o.Source, &o.CreatedAt)
	if err == nil {
		return &o, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, fmt.Errorf("store: opt-out nahi juda: %w", err)
	}
	err = d.pool.QueryRow(ctx, `
		SELECT phone, source, created_at FROM optouts
		WHERE customer_id = $1 AND phone = $2`,
		customerID, phone).Scan(&o.Phone, &o.Source, &o.CreatedAt)
	if err != nil {
		return nil, false, fmt.Errorf("store: maujooda opt-out nahi mila: %w", err)
	}
	return &o, false, nil
}

// AddOptoutForInstance instance ke malik customer ki suchi me
// number jodta hai — aane wale STOP par session parat yahi
// bulati hai. Instance na mile to (false, nil).
func (d *DB) AddOptoutForInstance(ctx context.Context, instanceID, phone, source string) (bool, error) {
	if !isUUID(instanceID) {
		return false, nil
	}
	if source != "stop" {
		source = "manual"
	}
	tag, err := d.pool.Exec(ctx, `
		INSERT INTO optouts (customer_id, phone, source)
		SELECT customer_id, $2, $3 FROM instances WHERE id = $1
		ON CONFLICT (customer_id, phone) DO NOTHING`,
		instanceID, phone, source)
	if err != nil {
		return false, fmt.Errorf("store: STOP opt-out nahi juda: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ListOptouts customer ki opt-out suchi nayi pehle deta hai.
func (d *DB) ListOptouts(ctx context.Context, customerID string) ([]Optout, error) {
	if !isUUID(customerID) {
		return nil, ErrNotFound
	}
	rows, err := d.pool.Query(ctx, `
		SELECT phone, source, created_at FROM optouts
		WHERE customer_id = $1 ORDER BY created_at DESC, phone ASC`, customerID)
	if err != nil {
		return nil, fmt.Errorf("store: opt-out suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []Optout{}
	for rows.Next() {
		var o Optout
		if err := rows.Scan(&o.Phone, &o.Source, &o.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: opt-out padh nahi paye: %w", err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: opt-out suchi adhuri: %w", err)
	}
	return out, nil
}

// DeleteOptout number ko suchi se hatata hai. Hata to true, tha
// hi nahi to false (galti nahi hai).
func (d *DB) DeleteOptout(ctx context.Context, customerID, phone string) (bool, error) {
	if !isUUID(customerID) {
		return false, ErrNotFound
	}
	tag, err := d.pool.Exec(ctx,
		`DELETE FROM optouts WHERE customer_id = $1 AND phone = $2`,
		customerID, phone)
	if err != nil {
		return false, fmt.Errorf("store: opt-out nahi hata: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// IsOptedOut batata hai number customer ki opt-out suchi me hai
// ya nahi.
func (d *DB) IsOptedOut(ctx context.Context, customerID, phone string) (bool, error) {
	var ok bool
	err := d.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM optouts
			WHERE customer_id = $1 AND phone = $2)`,
		customerID, phone).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("store: opt-out jaanch fail: %w", err)
	}
	return ok, nil
}

// OptedOutPhones diye numberon me se opt-out wale deta hai —
// batch banate samay ek hi query me saari jaanch ho jaye.
func (d *DB) OptedOutPhones(ctx context.Context, customerID string, phones []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(phones) == 0 {
		return out, nil
	}
	rows, err := d.pool.Query(ctx, `
		SELECT phone FROM optouts
		WHERE customer_id = $1 AND phone = ANY($2)`, customerID, phones)
	if err != nil {
		return nil, fmt.Errorf("store: opt-out jaanch fail: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var phone string
		if err := rows.Scan(&phone); err != nil {
			return nil, fmt.Errorf("store: opt-out padh nahi paye: %w", err)
		}
		out[phone] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: opt-out jaanch adhuri: %w", err)
	}
	return out, nil
}
